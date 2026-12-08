package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestHooksInstallWritesDocsPreCommitAndKeepsForeignHooks(t *testing.T) {
	repoRoot := t.TempDir()
	if out, err := exec.Command("git", "-C", repoRoot, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	vault := filepath.Join(repoRoot, ".tusker")
	if err := os.MkdirAll(vault, 0o755); err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(repoRoot, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho mine\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var typed *TuskerError
	if err := hooksInstallCmd(Args{"vault": vault}); !errors.As(err, &typed) || typed.Code != errorAlreadyExists {
		t.Fatalf("foreign hook replaced without --force: %v", err)
	}
	captureStdout(t, func() {
		if err := hooksInstallCmd(Args{"vault": vault, "force": "true"}); err != nil {
			t.Fatal(err)
		}
		// A hook Tusker wrote refreshes without --force.
		if err := hooksInstallCmd(Args{"vault": vault}); err != nil {
			t.Fatal(err)
		}
	})
	written, err := os.ReadFile(hook)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{docsHookMarker, "check --only docs --staged", "docs map"} {
		if !strings.Contains(string(written), want) {
			t.Fatalf("hook missing %q:\n%s", want, written)
		}
	}
}
