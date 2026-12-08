package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpsertTuskerPointerSkipsClaudeImportingAgents(t *testing.T) {
	dir := t.TempDir()
	claude := filepath.Join(dir, "CLAUDE.md")
	if err := os.WriteFile(claude, []byte("@AGENTS.md\n\n## Notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := upsertTuskerPointer(claude, "README.md"); err != nil || changed != "" {
		t.Fatalf("CLAUDE.md importing AGENTS.md changed=%q err=%v", changed, err)
	}
	agents := filepath.Join(dir, "AGENTS.md")
	if changed, err := upsertTuskerPointer(agents, "README.md"); err != nil || changed == "" {
		t.Fatalf("AGENTS.md changed=%q err=%v", changed, err)
	}
	raw, _ := os.ReadFile(claude)
	if strings.Contains(string(raw), tuskerPointerBegin) {
		t.Fatal("CLAUDE.md got a duplicate Tusker block")
	}
}
