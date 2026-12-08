package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestThinLifecycle walks the whole thin path in a real repo: start and done
// never refuse live work (gates, dependencies, uncommitted files are notes),
// done reruns nothing, a pending manual proof sends the task to review, and
// changes_requested reopens the task with a next action check accepts.
func TestThinLifecycle(t *testing.T) {
	slowTest(t)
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
	ran := filepath.Join(t.TempDir(), "ran")

	body := func(dir, manual string) string {
		b := "## Intent\nUpdate " + dir + ".\n\n## Acceptance\n| ID | Outcome | Proof |\n| --- | --- | --- |\n| A1 | " + dir + " is new | Verification A1 |\n"
		if manual != "" {
			b += "| A2 | the owner sees it | Verification A2 |\n"
		}
		b += "\n## Verification\n| Covers | Check | Result | Notes |\n|---|---|---|---|\n| A1 | command: echo x >> " + ran + " | pending | - |\n"
		if manual != "" {
			b += "| A2 | manual proof: " + manual + " | pending | - |\n"
		}
		return b
	}
	newTask := func(title, dir, manual string, extra Args) {
		bodyFile := filepath.Join(t.TempDir(), "body.md")
		if err := writeText(bodyFile, body(dir, manual)); err != nil {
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
	newTask("Src", "src", "", nil)
	newTask("Lib", "lib", "owner opens the screen", Args{"dependencies": "THN-T-0001:hard"})
	captureStdout(t, func() {
		if err := newCmd(Args{"vault": vault, "_pos0": "gate", "blocks": "THN-T-0001", "kind": "auth", "owner": "human:sarav",
			"action": "Add the API key", "verification": "key present", "why-agent-cannot": "only the owner holds the account", "by": "agent:a"}); err != nil {
			t.Fatal(err)
		}
	})
	status := func(id string) string { return stringField(walkthroughNote(t, vault, id).Data, "status") }
	done := func(ids ...string) (string, error) {
		var err error
		out := captureStdout(t, func() {
			err = doneCmd(Args{"vault": vault, "_pos": strings.Join(ids, " "), "by": "agent:a", "log": "gate.log"})
		})
		return out, err
	}

	var out string
	out = captureStdout(t, func() { err = startCmd(Args{"vault": vault, "_pos0": "THN-T-0002", "by": "agent:a"}) })
	if err != nil || !strings.Contains(out, "note: depends on THN-T-0001") {
		t.Fatalf("start with an unfinished dependency must note it, not refuse: %v\n%s", err, out)
	}

	// Uncommitted owned files and the open gate are noted; nothing runs.
	if err := writeText(filepath.Join(repo, "src", "f.txt"), "new\n"); err != nil {
		t.Fatal(err)
	}
	out, err = done("THN-T-0002", "THN-T-0001")
	if err != nil {
		t.Fatalf("done: %v\n%s", err, out)
	}
	for _, want := range []string{"THN-G-0001", "uncommitted under owned paths", "review: needs proof for A2 (manual proof: owner opens the screen)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("done output missing %q:\n%s", want, out)
		}
	}
	if !strings.HasPrefix(out, "THN-T-0002 review: needs proof") {
		t.Fatalf("the verdict line comes first, notes after:\n%s", out)
	}
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Fatal("done reran a check")
	}
	if status("THN-T-0001") != "done" || status("THN-T-0002") != "review" {
		t.Fatalf("statuses %s %s", status("THN-T-0001"), status("THN-T-0002"))
	}
	if task := walkthroughNote(t, vault, "THN-T-0001"); !strings.Contains(task.Body, "reported by agent:a at") || !strings.Contains(task.Body, "log gate.log") {
		t.Fatalf("done did not record the report:\n%s", task.Body)
	}

	// Recording the manual proof and running done again closes it.
	captureStdout(t, func() {
		if err := editCmd(Args{"vault": vault, "_pos0": "THN-T-0002", "verify": "A2|manual proof: owner opens the screen|pass|screenshot docs/s.png", "by": "agent:a"}); err != nil {
			t.Fatal(err)
		}
	})
	if out, err := done("THN-T-0002"); err != nil || status("THN-T-0002") != "done" {
		t.Fatalf("done after manual proof: %v %s\n%s", err, status("THN-T-0002"), out)
	}

	captureStdout(t, func() {
		if err := reviewCmd(Args{"vault": vault, "_pos0": "THN-T-0002", "verdict": "changes_requested", "summary": "rename", "by": "agent:rev"}); err != nil {
			t.Fatal(err)
		}
	})
	if status("THN-T-0002") != "rework" {
		t.Fatalf("changes_requested left %s", status("THN-T-0002"))
	}
	runGitDir(t, repo, "commit", "-q", "-am", "work")
	out = captureStdout(t, func() { _, err = validateCmd(Args{"vault": vault}) })
	if err != nil {
		t.Fatalf("check after the lifecycle: %v\n%s", err, out)
	}
	if _, err := os.Lstat(state); !os.IsNotExist(err) {
		t.Fatalf("the lifecycle touched the machine state root: %v", err)
	}
}
