package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Field reports (rzn, Nov 2026): done reran checks that had already passed on
// a build box, compiled on a laptop that must not build, and refused when
// other lanes touched the tree. Done now records the caller's report.
func TestThinDoneRunsNothingAndIgnoresOtherLanes(t *testing.T) {
	slowTest(t)
	vault, _, _ := adoptFixture(t, "APP-T-0001", nil)
	repo := v7RepoRoot(vault)
	counter := filepath.Join(t.TempDir(), "runs")
	dogfoodSetChecks(t, vault, "APP-T-0001", "echo x >> "+shellSingleQuote(counter)+"; exit 1")
	if err := writeText(filepath.Join(repo, "submitted.txt"), "another lane is mid-edit\n"); err != nil {
		t.Fatal(err)
	}
	runGitDir(t, repo, "commit", "-q", "--allow-empty", "-m", "peer moved main")
	var err error
	out := captureStdout(t, func() {
		err = doneCmd(Args{"vault": vault, "_pos": "APP-T-0001", "by": "agent:gate-owner", "log": "box:/runs/42.log"})
	})
	if err != nil {
		t.Fatalf("done refused: %v\n%s", err, out)
	}
	if _, err := os.Stat(counter); !os.IsNotExist(err) {
		t.Fatal("done ran a check")
	}
	task := walkthroughNote(t, vault, "APP-T-0001")
	head, _ := gitOutputTrim(repo, "rev-parse", "HEAD")
	if thinStatus(task) != "done" || stringField(task.Data, "closed_commit") != head {
		t.Fatalf("status %s commit %s, want done at %s", thinStatus(task), stringField(task.Data, "closed_commit"), head)
	}
	if !strings.Contains(task.Body, "reported by agent:gate-owner") || !strings.Contains(task.Body, "box:/runs/42.log") {
		t.Fatalf("missing report: %s", task.Body)
	}
}

func TestThinDoneNamesRefusals(t *testing.T) {
	slowTest(t)
	vault, _, _ := adoptFixture(t, "APP-T-0001", nil)
	var err error
	captureStdout(t, func() { err = thinDone(vault, []string{"APP-T-0001", "APP-T-9999"}, "agent:test", thinDoneOptions{}) })
	if err == nil || !strings.Contains(err.Error(), "APP-T-9999") || !strings.Contains(err.Error(), "task not found") {
		t.Fatalf("want a refusal naming the missing task, got %v", err)
	}
	if thinStatus(walkthroughNote(t, vault, "APP-T-0001")) != "done" {
		t.Fatal("a missing sibling kept a real task open")
	}
}

// A requirement with nothing proving it (11 Nov ARL-T-0011, 18/23 Nov manual
// proof rows) lands in review, never silently done.
func TestThinDoneUnprovenRequirementGoesToReview(t *testing.T) {
	vault, _, _ := adoptFixture(t, "APP-T-0001", nil)
	rewriteTaskFile(t, vault, "APP-T-0001", func(data map[string]any, body string) (map[string]any, string) {
		body = "## Intent\nShip it.\n\n## Acceptance\n| ID | Outcome | Proof |\n| --- | --- | --- |\n| A1 | builds | Verification A1 |\n| A2 | build1 timing measured | Verification A2 |\n\n" +
			"## Verification\n| Covers | Check | Result | Notes |\n|---|---|---|---|\n| A1 | command: true | pending | - |\n"
		return data, body
	})
	var err error
	out := captureStdout(t, func() { err = thinDone(vault, []string{"APP-T-0001"}, "agent:test", thinDoneOptions{}) })
	task := walkthroughNote(t, vault, "APP-T-0001")
	if err != nil || thinStatus(task) != "review" || !strings.Contains(out, "A2 (no check)") {
		t.Fatalf("want review naming A2: %v %s\n%s", err, thinStatus(task), out)
	}
	// The criteria print again at completion: A1 pass, A2 still visible as unproven.
	if !strings.Contains(out, "  A1    pass      builds") || !strings.Contains(out, "  A2    UNPROVEN  build1 timing measured") {
		t.Fatalf("done did not print each acceptance row with its proof state:\n%s", out)
	}
	if !strings.Contains(stringField(task.Data, "next_action"), "A2") {
		t.Fatalf("next_action does not name A2: %q", stringField(task.Data, "next_action"))
	}
}

// Field reports (rznlocal, rag_pdf_extract): done from a linked worktree
// recorded the vault checkout's HEAD instead of the caller's.
func TestThinDoneRecordsCallerWorktree(t *testing.T) {
	slowTest(t)
	vault, _, _ := adoptFixture(t, "APP-T-0001", nil)
	repo := v7RepoRoot(vault)
	tree := filepath.Join(t.TempDir(), "lane")
	runGitDir(t, repo, "worktree", "add", "-q", "-b", "lane", tree)
	runGitDir(t, tree, "commit", "-q", "--allow-empty", "-m", "lane work")
	laneHead, _ := gitOutputTrim(tree, "rev-parse", "HEAD")
	if got := thinCallerRepo(vault, tree); got != mustEvalSymlinks(t, tree) && got != tree {
		t.Fatalf("caller repo %s, want %s", got, tree)
	}
	captureStdout(t, func() {
		if err := thinDone(vault, []string{"APP-T-0001"}, "agent:test", thinDoneOptions{Dir: tree}); err != nil {
			t.Fatal(err)
		}
	})
	if got := stringField(walkthroughNote(t, vault, "APP-T-0001").Data, "closed_commit"); got != laneHead {
		t.Fatalf("closed_commit %s, want the worktree's %s", got, laneHead)
	}
	if got := thinCallerRepo(vault, t.TempDir()); got != repo {
		t.Fatalf("a non-repo dir must fall back to the vault checkout, got %s", got)
	}
}

func mustEvalSymlinks(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}
