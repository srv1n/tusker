package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Imported evidence is an explicit caller attestation, not an independently
// executed check. Exact command and full commit keep accidental reuse bounded.
func thinLoadCheckEvidence(repo, path string) (map[string]thinCheck, error) {
	checks := map[string]thinCheck{}
	if path == "" {
		return checks, nil
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var receipt struct {
		Commit string `json:"commit"`
		Checks []struct {
			Command string `json:"command"`
			Exit    *int   `json:"exit"`
			Log     string `json:"log"`
		} `json:"checks"`
	}
	if err := json.Unmarshal(body, &receipt); err != nil {
		return nil, fmt.Errorf("invalid check evidence: %w", err)
	}
	head, err := gitOutputTrim(repo, "rev-parse", "HEAD")
	if err != nil || head == "" || receipt.Commit != head {
		return nil, fmt.Errorf("check evidence commit must equal full HEAD (%s)", head)
	}
	if len(receipt.Checks) == 0 {
		return nil, fmt.Errorf("check evidence must contain checks")
	}
	for _, row := range receipt.Checks {
		if strings.TrimSpace(row.Command) == "" || row.Exit == nil || *row.Exit != 0 || row.Log == "" {
			return nil, fmt.Errorf("each evidence check requires command, exit: 0, and log")
		}
		log := row.Log
		if !filepath.IsAbs(log) {
			log = filepath.Join(repo, log)
		}
		output, err := os.ReadFile(log)
		if err != nil {
			return nil, fmt.Errorf("check evidence log: %w", err)
		}
		if len(output) == 0 {
			return nil, fmt.Errorf("check evidence log is empty: %s", log)
		}
		key := head + "\x00" + row.Command
		if _, exists := checks[key]; exists {
			return nil, fmt.Errorf("duplicate evidence command: %s", row.Command)
		}
		checks[key] = thinCheck{evidence: fmt.Sprintf("%s (sha256:%x)", log, sha256.Sum256(output))}
	}
	return checks, nil
}
