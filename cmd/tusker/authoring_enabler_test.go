package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// captureStderr returns what fn writes to os.Stderr.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	previous := os.Stderr
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan []byte, 1)
	go func() {
		out, _ := io.ReadAll(reader)
		done <- out
	}()
	os.Stderr = writer
	defer func() { os.Stderr = previous }()
	fn()
	_ = writer.Close()
	os.Stderr = previous
	out := <-done
	_ = reader.Close()
	return string(out)
}

func enablerCreateTask(t *testing.T, vault string, args Args, body string) (string, error) {
	t.Helper()
	args["vault"] = vault
	args["body-file"] = directAuthoringBodyPath(t, vault, "body-"+strings.ReplaceAll(args.String("title"), " ", "-")+".md", body)
	if args.String("owned-paths") == "" {
		args["owned-paths"] = "cmd/tusker"
	}
	if args.String("work-level") == "" {
		args["work-level"] = "standard"
	}
	var err error
	stderr := captureStderr(t, func() {
		captureStdout(t, func() { err = newAuthoredV7Task(args) })
	})
	return stderr, err
}

// A hand edit that left state_rev stale is adopted by `tusker edit`; the edit
// lands on top of it and a note says so.
func TestAuthorFixEditAdoptsHandEditedTask(t *testing.T) {
	vault := v7DirectTestVault(t)
	if _, err := enablerCreateTask(t, vault, Args{"title": "Hand edited", "quiet": "true"}, "# Hand edited\n\nOriginal body.\n"); err != nil {
		t.Fatal(err)
	}
	taskPath := filepath.Join(vault, "work", "tasks", "TSK-T-0001.md")
	data, body, err := parseFrontmatterMustRead(taskPath)
	if err != nil {
		t.Fatal(err)
	}
	storedRev := stringField(data, "state_rev")
	content, err := serializeDocument(data, body+"\nRow committed straight into the file.\n", v7FrontmatterOrder["task"])
	if err != nil {
		t.Fatal(err)
	}
	if err := writeText(taskPath, content); err != nil {
		t.Fatal(err)
	}
	stderr := captureStderr(t, func() {
		err = updateV7TaskCmd(Args{"vault": vault, "quiet": "true", "_pos0": "TSK-T-0001", "if-revision": storedRev, "title": "Hand edited v2", "by": "agent:builder"})
	})
	if err != nil {
		t.Fatalf("edit of a hand-edited task refused: %v", err)
	}
	if !strings.Contains(stderr, "note: TSK-T-0001 adopted a hand edit (state_rev refreshed)") {
		t.Fatalf("adoption note missing: %q", stderr)
	}
	after, afterBody, err := parseFrontmatterMustRead(taskPath)
	if err != nil {
		t.Fatal(err)
	}
	if stringField(after, "title") != "Hand edited v2" || !strings.Contains(afterBody, "Row committed straight into the file.") {
		t.Fatalf("edit lost the hand edit or the change: %#v\n%s", after, afterBody)
	}
	if !v7StateRevMatches(after, afterBody, stringField(after, "state_rev")) {
		t.Fatal("state_rev was not refreshed")
	}
}

// A genuine concurrent change still refuses, and the message alone names both
// revisions and the remedy.
func TestAuthorFixEditConcurrentChangeNamesBothRevisions(t *testing.T) {
	vault := v7DirectTestVault(t)
	if _, err := enablerCreateTask(t, vault, Args{"title": "Concurrent", "quiet": "true"}, "# Concurrent\n\nBody.\n"); err != nil {
		t.Fatal(err)
	}
	taskPath := filepath.Join(vault, "work", "tasks", "TSK-T-0001.md")
	data, _, err := parseFrontmatterMustRead(taskPath)
	if err != nil {
		t.Fatal(err)
	}
	current := stringField(data, "state_rev")
	err = updateV7TaskCmd(Args{"vault": vault, "quiet": "true", "_pos0": "TSK-T-0001", "if-revision": "sha256:stale", "title": "Late", "by": "agent:builder"})
	want := "changed since loaded (base sha256:stale, now " + current + "); rerun the command"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

// The CAS admission rule shared by every control write and the close write.
func TestAuthorFixCASAdmitRule(t *testing.T) {
	path := filepath.Join(t.TempDir(), "APP-T-0001.md")
	data := map[string]any{"id": "APP-T-0001", "title": "x"}
	body := "# body\n"
	clean := v7StateRev(data, body)
	data["state_rev"] = clean
	if adopted, err := v7CASAdmit(path, data, body, clean, false); err != nil || adopted {
		t.Fatalf("clean match = %v, %v", adopted, err)
	}
	if _, err := v7CASAdmit(path, data, body, "sha256:other", false); err == nil || !strings.Contains(err.Error(), "base sha256:other, now "+clean) {
		t.Fatalf("clean mismatch = %v", err)
	}
	edited := body + "hand edit\n"
	actual := v7StateRev(data, edited)
	var adopted bool
	var err error
	stderr := captureStderr(t, func() { adopted, err = v7CASAdmit(path, data, edited, actual, false) })
	if err != nil || !adopted || !strings.Contains(stderr, "APP-T-0001 adopted a hand edit") {
		t.Fatalf("base equal to the actual content rev should adopt: %v %v %q", adopted, err, stderr)
	}
	captureStderr(t, func() { adopted, err = v7CASAdmit(path, data, edited, clean, true) })
	if err != nil || !adopted {
		t.Fatalf("caller holding the disk content should adopt: %v %v", adopted, err)
	}
	if _, err := v7CASAdmit(path, data, edited, clean, false); err == nil || !strings.Contains(err.Error(), "now "+actual) {
		t.Fatalf("caller holding older content must refuse: %v", err)
	}
}

// `new task` accepts a 2-column acceptance table as written and reports every
// later blocker at once, with fixes and a minimal valid body.
func TestAuthorFixNewTaskReportsAllContractProblemsAtOnce(t *testing.T) {
	vault := v7DirectTestVault(t)
	body := strings.Join([]string{
		"# Two column",
		"",
		"## Acceptance",
		"",
		"| ID | Outcome |",
		"|---|---|",
		"| A1 | Parser accepts the input. |",
		"| A2 | Errors name the line. |",
		"| A3 | Docs describe the format. |",
		"",
		"## Verification",
		"",
		"| Covers | Check | Result | Notes |",
		"|---|---|---|---|",
		"| A1 | command: go test ./cmd/tusker -run TestParser -count=1 | pending | - |",
		"| A2 | reviewer reads the error output | pending | - |",
		"| AC9 | command: go vet ./cmd/tusker | pending | - |",
		"| A3 | go test ./docs |",
		"",
	}, "\n")
	stderr, err := enablerCreateTask(t, vault, Args{"title": "Two column"}, body)
	if err != nil {
		t.Fatalf("2-column acceptance table refused: %v", err)
	}
	if _, err := os.Stat(filepath.Join(vault, "work", "tasks", "TSK-T-0001.md")); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"would keep this task from closing",
		`Verification row "| A3 | go test ./docs |" has 2 column(s)`,
		`Covers "AC9" names no Acceptance ID (IDs are A1, A2, A3)`,
		"A2 is checked only by reviewer reads the error output, which done cannot run",
		"no Verification row covers A3",
		"fix: ",
		"Minimal valid body:",
		"| A1 | command: <shell command that exits 0 when A1 holds> | pending | - |",
	} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("report missing %q:\n%s", want, stderr)
		}
	}

	// A body whose every acceptance ID has a command row produces no report.
	clean := "# Clean\n\n## Acceptance\n\n- A1: Parser accepts the input.\n\n## Verification\n\n| Covers | Check | Result | Notes |\n|---|---|---|---|\n| A1 | command: go test ./cmd/tusker -run TestParser -count=1 | pending | - |\n"
	stderr, err = enablerCreateTask(t, vault, Args{"title": "Clean"}, clean)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stderr, "would keep this task from closing") {
		t.Fatalf("clean body reported problems:\n%s", stderr)
	}
}

// `- A1: ...` bullets are acceptance IDs as written.
func TestAuthorFixAcceptanceBulletIDs(t *testing.T) {
	body := "## Acceptance\n\n- A1: first outcome\n* A2: second outcome\n- plain note without an id\n- [ ] A3 checkbox outcome\n"
	got := strings.Join(v7AcceptanceIDs(body), ",")
	if got != "A1,A2,A3" {
		t.Fatalf("acceptance IDs = %q", got)
	}
}

// Priority and risk never upgrade the work level the author chose; any rule
// that still keys off risk is stated in the `new task` output.
func TestAuthorFixPriorityRiskKeepAuthoredWorkLevel(t *testing.T) {
	vault := v7DirectTestVault(t)
	body := "# Urgent\n\n## Acceptance\n\n- A1: It works.\n\n## Verification\n\n| Covers | Check | Result | Notes |\n|---|---|---|---|\n| A1 | command: go test ./cmd/tusker -count=1 | pending | - |\n"
	stderr, err := enablerCreateTask(t, vault, Args{"title": "Urgent", "work-level": "standard", "priority": "p0", "risk": "high"}, body)
	if err != nil {
		t.Fatalf("standard p0/high task refused: %v", err)
	}
	data, _, err := parseFrontmatterMustRead(filepath.Join(vault, "work", "tasks", "TSK-T-0001.md"))
	if err != nil {
		t.Fatal(err)
	}
	if stringField(data, "work_level") != "standard" || stringField(data, "readiness") != "ready" {
		t.Fatalf("work level or readiness changed: %#v\nstderr: %s", data, stderr)
	}
	if strings.Contains(stderr, "spec_refs") {
		t.Fatalf("standard task was held for spec_refs: %s", stderr)
	}
	if !strings.Contains(stderr, "note: TSK-T-0001 risk high: tasks that depend on this one wait for it to be done") || !strings.Contains(stderr, "the work level stays standard") {
		t.Fatalf("risk rule note missing: %s", stderr)
	}
	if v7TaskIsDemanding(map[string]any{"work_level": "standard", "priority": "p0", "risk": "high"}) {
		t.Fatal("standard p0/high must not be demanding")
	}
	if !v7TaskIsDemanding(map[string]any{"work_level": "demanding", "priority": "p3", "risk": "low"}) {
		t.Fatal("authored demanding must stay demanding")
	}
}

// A spec_ref naming any existing file in the repo resolves at creation.
func TestAuthorFixSpecRefAnyExistingFile(t *testing.T) {
	vault := v7DirectTestVault(t)
	if err := writeText(filepath.Join(v7RepoRoot(vault), "docs", "architecture", "audit.md"), "# Audit\n\n## Findings\n\nText.\n"); err != nil {
		t.Fatal(err)
	}
	body := "# Linked\n\n## Acceptance\n\n- A1: It works.\n\n## Verification\n\n| Covers | Check | Result | Notes |\n|---|---|---|---|\n| A1 | command: go test ./cmd/tusker -count=1 | pending | - |\n"
	if _, err := enablerCreateTask(t, vault, Args{"title": "Linked", "work-level": "demanding", "spec-refs": "docs/architecture/audit.md#Findings"}, body); err != nil {
		t.Fatalf("existing docs/architecture file refused as spec_ref: %v", err)
	}
	data, _, err := parseFrontmatterMustRead(filepath.Join(vault, "work", "tasks", "TSK-T-0001.md"))
	if err != nil {
		t.Fatal(err)
	}
	if stringField(data, "readiness") != "ready" {
		t.Fatalf("demanding task with a resolvable spec_ref was held: %#v", data)
	}
	if msg, _ := v7SpecRefError(vault, "docs/architecture/missing.md", nil); !strings.Contains(msg, "missing target") {
		t.Fatalf("missing file should still fail: %q", msg)
	}
}

// A verification edit on a task hand-edited before this command started must
// apply, not loop on CAS_CONFLICT: the body changes, so body equality cannot
// prove the load was current, but the file's age does.
func TestVerifyEditAdoptsHandEditMadeBeforeTheCommand(t *testing.T) {
	vault := v7DirectTestVault(t)
	if _, err := enablerCreateTask(t, vault, Args{"title": "Hand edited", "quiet": "true"}, "# Hand edited\n\nOriginal body.\n"); err != nil {
		t.Fatal(err)
	}
	taskPath := filepath.Join(vault, "work", "tasks", "TSK-T-0001.md")
	data, body, err := parseFrontmatterMustRead(taskPath)
	if err != nil {
		t.Fatal(err)
	}
	content, err := serializeDocument(data, body+"\nA row edited by hand.\n", v7FrontmatterOrder["task"])
	if err != nil {
		t.Fatal(err)
	}
	if err := writeText(taskPath, content); err != nil {
		t.Fatal(err)
	}
	past := v7ProcessStart.Add(-time.Minute)
	if err := os.Chtimes(taskPath, past, past); err != nil {
		t.Fatal(err)
	}
	invalidateCachedNote(taskPath)
	_, err = upsertV7Verifications(vault, "TSK-T-0001", []v7VerificationRow{{CoverText: "A1", Check: "command: go test ./pkg", Result: "pending", Notes: "-"}}, "agent:builder", Args{})
	if err != nil {
		t.Fatalf("verify edit of a hand-edited task refused: %v", err)
	}
	_, afterBody, _ := parseFrontmatterMustRead(taskPath)
	if !strings.Contains(afterBody, "A row edited by hand.") || !strings.Contains(afterBody, "go test ./pkg") {
		t.Fatalf("edit lost the hand edit or the row:\n%s", afterBody)
	}
}
