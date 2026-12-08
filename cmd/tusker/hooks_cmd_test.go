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
	for _, want := range []string{docsHookMarker, "exec tusker check --only docs --staged"} {
		if !strings.Contains(string(written), want) {
			t.Fatalf("hook missing %q:\n%s", want, written)
		}
	}
	if strings.Contains(string(written), "git add") {
		t.Fatalf("hook stages files:\n%s", written)
	}
}

// A core.hooksPath outside the repository (a global setting) is refused
// unless --force, so one repository cannot install a machine-wide hook.
func TestHooksInstallRefusesHooksDirOutsideRepository(t *testing.T) {
	repoRoot := t.TempDir()
	if out, err := exec.Command("git", "-C", repoRoot, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	vault := filepath.Join(repoRoot, ".tusker")
	if err := os.MkdirAll(vault, 0o755); err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(t.TempDir(), "global-hooks")
	if out, err := exec.Command("git", "-C", repoRoot, "config", "core.hooksPath", shared).CombinedOutput(); err != nil {
		t.Fatalf("git config: %v %s", err, out)
	}
	var typed *TuskerError
	if err := hooksInstallCmd(Args{"vault": vault}); !errors.As(err, &typed) || typed.Code != errorInvalidArg || !strings.Contains(err.Error(), shared) {
		t.Fatalf("hook outside the repository not refused: %v", err)
	}
	if _, err := os.Stat(filepath.Join(shared, "pre-commit")); !os.IsNotExist(err) {
		t.Fatalf("hook written outside the repository: %v", err)
	}
	// A repository-local hooks path is fine.
	if out, err := exec.Command("git", "-C", repoRoot, "config", "core.hooksPath", ".githooks").CombinedOutput(); err != nil {
		t.Fatalf("git config: %v %s", err, out)
	}
	captureStdout(t, func() {
		if err := hooksInstallCmd(Args{"vault": vault}); err != nil {
			t.Fatal(err)
		}
	})
	if _, err := os.Stat(filepath.Join(repoRoot, ".githooks", "pre-commit")); err != nil {
		t.Fatalf("repository hook not written: %v", err)
	}
}
