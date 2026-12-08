package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCompanionSkillsInstallBesideTuskerAndKeepLinks(t *testing.T) {
	home := t.TempDir()
	tusker := filepath.Join(home, ".claude", "skills", currentSkillInstallDir)
	if err := installSkillPayloadWithMode(tusker, skillInstallModeCopy); err != nil {
		t.Fatal(err)
	}
	installed, err := installCompanionSkills(tusker, skillInstallModeCopy, "", "")
	if err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(home, ".claude", "skills", "tusker-docs-consolidate")
	if len(installed) != 1 || installed[0].Path != copied || installed[0].Mode != skillInstallModeCopy {
		t.Fatalf("installed = %#v", installed)
	}
	for _, rel := range []string{"SKILL.md", "references/PLAYBOOK.md"} {
		if !fileExists(filepath.Join(copied, filepath.FromSlash(rel))) {
			t.Fatalf("copy lacks %s", rel)
		}
	}
	if fileExists(filepath.Join(copied, "bundle.go")) {
		t.Fatal("copy ships the Go embed file")
	}

	// A developer's live link into a checkout is kept, not replaced by a copy.
	agents := filepath.Join(home, ".agents", "skills")
	if err := os.MkdirAll(agents, 0o755); err != nil {
		t.Fatal(err)
	}
	linkTarget, err := filepath.Abs(filepath.Join("..", "..", "skills", "tusker-docs-consolidate"))
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(agents, "tusker-docs-consolidate")
	if err := os.Symlink(linkTarget, link); err != nil {
		t.Fatal(err)
	}
	installed, err = installCompanionSkills(filepath.Join(agents, currentSkillInstallDir), skillInstallModeCopy, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(link); err != nil || got != linkTarget || len(installed) != 1 || installed[0].LinkTo != linkTarget {
		t.Fatalf("live link not kept: readlink=%q err=%v installed=%#v", got, err, installed)
	}
}
