package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Lint without running a check or compiling: the shell parses syntax; Cargo
// supplies its own manifest model. Findings warn because tasks may target
// packages/features that their implementation has yet to introduce.
func checkCommandWarnings(repo, body string) []string {
	var warnings []string
	seen := map[string]bool{}
	for _, row := range parseV7VerificationRows(body) {
		command, ok := v7VerificationCommand(row.Check)
		if !ok || command == "" || seen[command] {
			continue
		}
		seen[command] = true
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		cmd := exec.CommandContext(ctx, "/bin/sh", "-n", "-c", command)
		cmd.Dir = repo
		output, err := cmd.CombinedOutput()
		cancel()
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("check %q has invalid shell syntax: %s", command, strings.TrimSpace(string(output))))
			continue
		}
		for _, warning := range checkCargoCommandWarnings(repo, command) {
			warnings = append(warnings, fmt.Sprintf("check %q: %s", command, warning))
		}
	}
	return warnings
}

func checkCargoCommandWarnings(repo, command string) []string {
	// shortcut: inspect direct Cargo invocations only; wrappers and shell
	// pipelines need their own preflight rather than guessed shell execution.
	if strings.ContainsAny(command, "$`;&|<>\n()") {
		return nil
	}
	fields, err := shellLikeFields(command)
	if err != nil || len(fields) < 2 || filepath.Base(fields[0]) != "cargo" {
		return nil
	}
	args := fields[1:]
	if strings.HasPrefix(args[0], "+") {
		args = args[1:]
	}
	if len(args) == 0 {
		return nil
	}
	switch args[0] {
	case "test", "check", "build", "clippy", "nextest":
	default:
		return nil
	}
	var packages, features []string
	manifest := ""
	workspace := false
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		key, value, equal := strings.Cut(arg, "=")
		switch key {
		case "--package", "-p", "--features", "-F", "--manifest-path":
			if !equal {
				if i+1 >= len(args) {
					return []string{"missing value for " + key}
				}
				i++
				value = args[i]
			}
			switch key {
			case "--package", "-p":
				packages = append(packages, value)
			case "--features", "-F":
				features = append(features, strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ' ' })...)
			case "--manifest-path":
				manifest = value
			}
		case "--workspace", "--all":
			workspace = true
		}
	}
	if len(packages) == 0 && len(features) == 0 {
		return nil
	}
	metadataArgs := []string{"metadata", "--format-version", "1", "--no-deps", "--offline"}
	if manifest != "" {
		metadataArgs = append(metadataArgs, "--manifest-path", manifest)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, fields[0], metadataArgs...)
	cmd.Dir = repo
	output, err := cmd.Output()
	if err != nil {
		return []string{"Cargo package/feature preflight unavailable (offline metadata failed); validate the manifest before running this check"}
	}
	var metadata struct {
		Packages []struct {
			ID       string                     `json:"id"`
			Name     string                     `json:"name"`
			Features map[string]json.RawMessage `json:"features"`
		} `json:"packages"`
		Default []string `json:"workspace_default_members"`
	}
	if err := json.Unmarshal(output, &metadata); err != nil {
		return []string{"Cargo metadata could not be decoded"}
	}
	selected := map[string]bool{}
	var warnings []string
	for _, name := range packages {
		if strings.ContainsAny(name, "*?[#:@/") {
			return nil
		}
		found := false
		for _, pkg := range metadata.Packages {
			if pkg.Name == name {
				selected[pkg.ID] = true
				found = true
			}
		}
		if !found {
			warnings = append(warnings, "Cargo package does not exist: "+name)
		}
	}
	if len(packages) == 0 {
		for _, id := range metadata.Default {
			selected[id] = true
		}
		if workspace || len(metadata.Default) == 0 {
			for _, pkg := range metadata.Packages {
				selected[pkg.ID] = true
			}
		}
	}
	for _, feature := range features {
		// Dependency features and package-qualified features have different Cargo
		// resolution rules; leave those to Cargo rather than falsely rejecting them.
		if strings.Contains(feature, "/") {
			continue
		}
		found := false
		for _, pkg := range metadata.Packages {
			if selected[pkg.ID] {
				if _, ok := pkg.Features[feature]; ok {
					found = true
				}
			}
		}
		if !found {
			warnings = append(warnings, "Cargo feature does not exist in selected packages: "+feature)
		}
	}
	return warnings
}
