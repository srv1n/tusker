package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagedInstructionsNeedConsentAndKeepSymlinks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	claude := filepath.Join(home, ".claude", "CLAUDE.md")
	writeDocsFixture(t, home, ".claude/CLAUDE.md", "# Rules\n\nMine.\n")
	writeDocsFixture(t, home, ".config/tusker/config.yaml", "automation:\n    concurrency: {}\n")
	for _, link := range []string{".codex/AGENTS.md", ".gemini/GEMINI.md"} {
		path := filepath.Join(home, filepath.FromSlash(link))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(claude, path); err != nil {
			t.Fatal(err)
		}
	}
	repo := t.TempDir()
	writeDocsFixture(t, repo, "AGENTS.md", "# Repo\n\n"+tuskerPointerBegin+"\nold\n"+tuskerPointerEnd+"\n\nAfter.\n")
	args := Args{"repo": repo}

	// Non-interactive without consent: nothing global, nothing stored.
	mode, err := resolveManageInstructions(args, strings.NewReader(""), false)
	if err != nil || mode != manageInstructionsNone {
		t.Fatalf("mode = %q, %v", mode, err)
	}
	if changes, _ := planInstructionBlocks(mode, repo); len(changes) != 0 {
		t.Fatalf("no consent planned %v", changes)
	}

	// A TTY answer is stored once beside the other config lines.
	mode, err = resolveManageInstructions(args, strings.NewReader("both\n"), true)
	if err != nil || mode != "both" {
		t.Fatalf("mode = %q, %v", mode, err)
	}
	config, _ := os.ReadFile(filepath.Join(home, ".config/tusker/config.yaml"))
	if string(config) != "automation:\n    concurrency: {}\nmanage_instructions: both\n" {
		t.Fatalf("config = %q", config)
	}
	changes, err := planInstructionBlocks(mode, repo)
	if err != nil || len(changes) != 2 {
		t.Fatalf("changes = %#v, %v", changes, err)
	}
	if _, err := applyInstructionBlocks(changes, false, true); err != nil {
		t.Fatal(err)
	}
	for _, link := range []string{".codex/AGENTS.md", ".gemini/GEMINI.md"} {
		if info, err := os.Lstat(filepath.Join(home, filepath.FromSlash(link))); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("%s is no longer a symlink", link)
		}
	}
	global, _ := os.ReadFile(claude)
	if !strings.HasPrefix(string(global), "# Rules\n\nMine.\n\n"+globalInstructionsBegin+"\n## Tusker") || !strings.Contains(string(global), "tusker new doc <subject>") {
		t.Fatalf("global file = %q", global)
	}
	repoAgents, _ := os.ReadFile(filepath.Join(repo, "AGENTS.md"))
	if strings.Contains(string(repoAgents), "\nold\n") || !strings.HasPrefix(string(repoAgents), "# Repo\n\n"+tuskerPointerBegin) || !strings.HasSuffix(string(repoAgents), tuskerPointerEnd+"\n\nAfter.\n") {
		t.Fatalf("repo AGENTS.md = %q", repoAgents)
	}

	// A second run changes nothing; the stored answer is reused.
	mode, _ = resolveManageInstructions(Args{}, strings.NewReader(""), false)
	changes, _ = planInstructionBlocks(mode, repo)
	if changed, _ := applyInstructionBlocks(changes, true, true); len(changed) != 0 {
		t.Fatalf("second run changed %v", changed)
	}
}
