package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestRepoInstallKeepsTrackedSkillCopies: a repo that commits its skills as
// real files gets them refreshed as copies, never swapped for symlinks, and
// no untracked companion skill is added beside them.
func TestRepoInstallKeepsTrackedSkillCopies(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	git("config", "user.email", "test@example.com")
	git("config", "user.name", "Tusker Test")
	for _, dir := range []string{".agents", ".claude"} {
		if err := writeText(filepath.Join(repo, dir, "skills", "tusker", "SKILL.md"), "stale copy\n"); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".agents/skills/tusker/SKILL.md", ".claude/skills/tusker/SKILL.md")
	git("commit", "-q", "-m", "skills as copies")

	if err := updateCmd(Args{"repo": repo, "repo-only": "true", "skills-only": "true", "no-bin": "true", "quiet": "true"}); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{".agents", ".claude"} {
		destination := filepath.Join(repo, dir, "skills", "tusker")
		info, err := os.Lstat(destination)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			t.Fatalf("%s must stay a real folder, got %v %v", destination, info, err)
		}
		raw, err := os.ReadFile(filepath.Join(destination, "SKILL.md"))
		if err != nil || strings.Contains(string(raw), "stale copy") {
			t.Fatalf("%s/SKILL.md was not refreshed: %v", destination, err)
		}
		if _, err := os.Lstat(filepath.Join(repo, dir, "skills", "tusker-docs-consolidate")); !os.IsNotExist(err) {
			t.Fatalf("an untracked companion skill was added under %s: %v", dir, err)
		}
	}
}

// TestPointerBlockNamesDocsOnlyWithADocsTree: the managed block names
// docs/system/INDEX.md and `tusker docs find` only when docs/system exists;
// otherwise it says how to start the tree.
func TestPointerBlockNamesDocsOnlyWithADocsTree(t *testing.T) {
	with := renderTuskerPointerBlock(".tusker/README.md", true)
	without := renderTuskerPointerBlock(".tusker/README.md", false)
	if !strings.Contains(with, "docs/system/INDEX.md") || !strings.Contains(with, "tusker docs find") {
		t.Fatalf("block with a docs tree must name its map and docs find:\n%s", with)
	}
	if strings.Contains(without, "docs/system/INDEX.md") || strings.Contains(without, "tusker docs find") {
		t.Fatalf("block without a docs tree must not name docs find or the map:\n%s", without)
	}
	if !strings.Contains(without, "tusker-docs-consolidate") || !strings.Contains(without, "tusker new doc") {
		t.Fatalf("block without a docs tree must say how to start one:\n%s", without)
	}
	repo := t.TempDir()
	agents := filepath.Join(repo, "AGENTS.md")
	if _, err := upsertTuskerPointer(agents, ".tusker/README.md"); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(agents); strings.Contains(string(raw), "tusker docs find") {
		t.Fatalf("AGENTS.md in a repo without docs/system names docs find:\n%s", raw)
	}
}
