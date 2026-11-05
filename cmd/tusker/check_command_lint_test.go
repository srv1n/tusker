package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckCommandShellSyntax(t *testing.T) {
	repo := t.TempDir()
	body := "## Verification\n| Covers | Check | Result | Notes |\n|---|---|---|---|\n| A1 | command: echo 'unterminated | pending | - |\n"
	if warnings := checkCommandWarnings(repo, body); len(warnings) != 1 || !strings.Contains(warnings[0], "shell syntax") {
		t.Fatalf("warnings: %v", warnings)
	}
	marker := filepath.Join(repo, "executed")
	body = strings.ReplaceAll(body, "echo 'unterminated", "touch "+shellSingleQuote(marker))
	if warnings := checkCommandWarnings(repo, body); len(warnings) != 0 {
		t.Fatal(warnings)
	}
	if fileExists(marker) {
		t.Fatal("lint executed the check")
	}
}

func TestCheckCommandCargoFeaturesAndPackages(t *testing.T) {
	if _, err := exec.LookPath("cargo"); err != nil {
		t.Skip("Cargo unavailable")
	}
	repo := t.TempDir()
	if err := writeText(filepath.Join(repo, "Cargo.toml"), "[package]\nname = \"core-check\"\nversion = \"0.1.0\"\nedition = \"2021\"\n[features]\nreal = []\n"); err != nil {
		t.Fatal(err)
	}
	if err := writeText(filepath.Join(repo, "src/lib.rs"), "pub fn ready() {}\n"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ command, want string }{
		{"cargo test -p core-check --features real", ""},
		{"cargo test -p core-check --features cloud-index", "feature does not exist"},
		{"cargo test --package missing-crate", "package does not exist"},
		{"cargo test --features=cloud-index", "feature does not exist"},
		{"make cargo-test", ""},
	} {
		warnings := checkCargoCommandWarnings(repo, tc.command)
		if tc.want == "" && len(warnings) != 0 || tc.want != "" && !strings.Contains(strings.Join(warnings, " "), tc.want) {
			t.Fatalf("%s: %v", tc.command, warnings)
		}
	}
	if dirExists(filepath.Join(repo, "target")) {
		t.Fatal("preflight compiled code")
	}
}
