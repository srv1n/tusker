package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestThinLifecycle walks the whole thin path in a real repo: a blocking gate
// stops start and done, a failing check keeps its log, uncommitted owned
// paths refuse, a dependency closes before its dependent whatever the order,
// and changes_requested reopens the task with a next action check accepts.
func TestThinLifecycle(t *testing.T) {
	// The state root does not exist and must stay that way: the interactive
	// path needs no machine-global runtime state.
	state := filepath.Join(t.TempDir(), "state")
	t.Setenv("TUSKER_STATE_ROOT", state)
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runGitDir(t, repo, "init", "-q")
	runGitDir(t, repo, "config", "user.email", "test@example.com")
	runGitDir(t, repo, "config", "user.name", "Thin Test")
	runGitDir(t, repo, "commit", "-q", "--allow-empty", "-m", "init")
	t.Chdir(repo)
	captureStdout(t, func() {
		if err := initCmd(Args{"yes": "true"}); err != nil {
			t.Fatal(err)
		}
	})
	vault := filepath.Join(repo, ".tusker")
	for _, dir := range []string{"src", "lib"} {
		if err := writeText(filepath.Join(repo, dir, "f.txt"), "old\n"); err != nil {
			t.Fatal(err)
		}
	}
	runGitDir(t, repo, "add", "-A")
	runGitDir(t, repo, "commit", "-q", "-m", "base")

	body := func(dir string) string {
		return "## Intent\nUpdate " + dir + ".\n\n## Acceptance\n| ID | Outcome | Proof |\n| --- | --- | --- |\n| A1 | " + dir + " is new | Verification A1 |\n\n" +
			"## Verification\n| Covers | Check | Result | Notes |\n|---|---|---|---|\n| A1 | command: grep -q new " + dir + "/f.txt | pending | - |\n"
	}
	newTask := func(title, dir string, extra Args) {
		bodyFile := filepath.Join(t.TempDir(), "body.md")
		if err := writeText(bodyFile, body(dir)); err != nil {
			t.Fatal(err)
		}
		args := Args{"vault": vault, "_pos0": "task", "title": title, "work-level": "light", "body-file": bodyFile,
			"epic": "THN", "owned-paths": dir, "status": "ready", "by": "agent:a"}
		for k, v := range extra {
			args[k] = v
		}
		captureStdout(t, func() {
			if err := newCmd(args); err != nil {
				t.Fatal(err)
			}
		})
	}
	newTask("Src", "src", nil)
	newTask("Lib", "lib", Args{"dependencies": "THN-T-0001:hard"})
	captureStdout(t, func() {
		if err := newCmd(Args{"vault": vault, "_pos0": "gate", "blocks": "THN-T-0001", "kind": "auth", "owner": "human:sarav",
			"action": "Add the API key", "verification": "key present", "why-agent-cannot": "only the owner holds the account", "by": "agent:a"}); err != nil {
			t.Fatal(err)
		}
	})
	status := func(id string) string { return stringField(walkthroughNote(t, vault, id).Data, "status") }
	done := func(ids ...string) (string, error) {
		var err error
		out := captureStdout(t, func() { err = doneCmd(Args{"vault": vault, "_pos": strings.Join(ids, " "), "by": "agent:a"}) })
		return out, err
	}

	if err := startCmd(Args{"vault": vault, "_pos0": "THN-T-0001", "by": "agent:a"}); err == nil || !strings.Contains(err.Error(), "THN-G-0001") {
		t.Fatalf("start with an open gate: %v", err)
	}
	if err := startCmd(Args{"vault": vault, "_pos0": "THN-T-0002", "by": "agent:a"}); err == nil || !strings.Contains(err.Error(), "depends on THN-T-0001") {
		t.Fatalf("start with an unfinished dependency: %v", err)
	}
	captureStdout(t, func() {
		if err := editCmd(Args{"vault": vault, "_pos0": "THN-G-0001", "status": "satisfied", "evidence": "key added", "by": "human:sarav"}); err != nil {
			t.Fatal(err)
		}
	})

	if out, err := done("THN-T-0001"); err == nil || !strings.Contains(out, "checks failed") {
		t.Fatalf("done with a failing check: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(vault, "scratch", "THN-T-0001", "check-1.log")); err != nil {
		t.Fatalf("failing check log: %v", err)
	}
	for _, dir := range []string{"src", "lib"} {
		if err := writeText(filepath.Join(repo, dir, "f.txt"), "new\n"); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := done("THN-T-0001"); err == nil || !strings.Contains(out, "commit first") {
		t.Fatalf("done with uncommitted owned paths: %v\n%s", err, out)
	}
	runGitDir(t, repo, "commit", "-q", "-am", "work")
	if out, err := done("THN-T-0002", "THN-T-0001"); err != nil {
		t.Fatalf("done in reverse dependency order: %v\n%s", err, out)
	}
	if status("THN-T-0001") != "done" || status("THN-T-0002") != "done" {
		t.Fatalf("statuses %s %s", status("THN-T-0001"), status("THN-T-0002"))
	}

	captureStdout(t, func() {
		if err := reviewCmd(Args{"vault": vault, "_pos0": "THN-T-0002", "verdict": "changes_requested", "summary": "rename", "by": "agent:rev"}); err != nil {
			t.Fatal(err)
		}
	})
	if status("THN-T-0002") != "rework" {
		t.Fatalf("changes_requested left %s", status("THN-T-0002"))
	}
	out := captureStdout(t, func() { _, err = validateCmd(Args{"vault": vault}) })
	if err != nil {
		t.Fatalf("check after the lifecycle: %v\n%s", err, out)
	}
	if _, err := os.Lstat(state); !os.IsNotExist(err) {
		t.Fatalf("the lifecycle touched the machine state root: %v", err)
	}
}
