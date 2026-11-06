package main

import (
	"crypto/sha256"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func wmTreeSnapshot(t *testing.T, root string) map[string][32]byte {
	t.Helper()
	out := map[string][32]byte{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[p] = sha256.Sum256(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
func TestWorkMeasurementCommandPublicReadOnly(t *testing.T) {
	vault := automationTestVault(t)
	mustRunPickupTest(t, Args{"vault": vault, "quiet": "true", "epic": "APP", "title": "Measured work", "risk": "low", "priority": "p0", "owned-paths": "src", "v7": "true"}, newV7Task)
	state := DefaultStateRoot()
	if err := os.MkdirAll(state, 0700); err != nil {
		t.Fatal(err)
	}
	// An unrelated digest sentinel must survive collection and public dispatch byte-for-byte.
	if err := os.WriteFile(filepath.Join(state, "digest-watermark-sentinel"), []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	beforeVault, beforeState := wmTreeSnapshot(t, vault), wmTreeSnapshot(t, state)
	var report WorkMeasurement
	output := captureStdout(t, func() {
		code, err := run("measure", Args{"vault": vault, "tasks": "APP-T-0001", "json": "true"})
		if err != nil || code != 0 {
			t.Fatalf("dispatch %d %v", code, err)
		}
	})
	if err := json.Unmarshal([]byte(output), &report); err != nil {
		t.Fatal(err)
	}
	if report.Schema != WorkMeasurementSchema || report.Metrics == nil || report.Metrics.CohortTasks != 1 || report.Metrics.UnresolvedTasks != 1 {
		t.Fatalf("bad report %s", output)
	}
	if report.Metrics.Tokens.Value != nil || report.Metrics.AcceptedOutcomes.Value != nil {
		t.Fatal("missing evidence became measured outcome")
	}
	markdown := captureStdout(t, func() {
		if err := measureCmd(Args{"vault": vault, "tasks": "APP-T-0001"}); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(markdown, "1 tasks; 0 closed; 1 unresolved; 0 attempts") || !strings.Contains(markdown, "unknown") || !strings.Contains(markdown, "APP-T-0001") {
		t.Fatalf("markdown missing values: %s", markdown)
	}
	if !reflect.DeepEqual(beforeVault, wmTreeSnapshot(t, vault)) || !reflect.DeepEqual(beforeState, wmTreeSnapshot(t, state)) {
		t.Fatal("read-only measurement mutated vault/runtime state")
	}
	help := captureStdout(t, func() {
		if code, err := run("help", Args{"_pos": "measure"}); err != nil || code != 0 {
			t.Fatalf("help %d %v", code, err)
		}
	})
	if !strings.Contains(help, "--transcripts") || !strings.Contains(help, "--prices") || !strings.Contains(help, "--tasks") {
		t.Fatalf("public help missing command options: %s", help)
	}
}
func TestWorkMeasurementCommandSelectionAndRendering(t *testing.T) {
	if err := measureCmd(Args{}); err == nil {
		t.Fatal("implicit cohort accepted")
	}
	ids := []string{}
	for i := 0; i < 101; i++ {
		ids = append(ids, "TASK"+strings.Repeat("x", i))
	}
	if err := measureCmd(Args{"tasks": strings.Join(ids, ",")}); err == nil {
		t.Fatal("unbounded cohort accepted")
	}
	vault := automationTestVault(t)
	if err := measureCmd(Args{"vault": vault, "tasks": "OTHER-T-0001"}); err == nil {
		t.Fatal("cross-project task accepted")
	}
	r := wmTestReport(wmTestUsage("u", "delta", 42))
	m := BuildWorkMeasurementMetrics(r, nil)
	r.Metrics = &m
	text := renderWorkMeasurementMarkdown(r)
	if !strings.Contains(text, "| Measured tokens | 42 | observed") || !strings.Contains(text, "model") {
		t.Fatalf("render disagrees: %s", text)
	}
	r.Signals = &WorkMeasurementSignals{Explanations: []WorkMeasurementSignalExplanation{{Rule: "command_rules", State: "unknown", Reason: "no observations"}}}
	if !strings.Contains(renderWorkMeasurementMarkdown(r), "no observations") {
		t.Fatal("missing unknown signal explanation")
	}
}

func TestWorkMeasurementCommandActualTaskEvidence(t *testing.T) {
	task := WorkMeasurementTask{TaskID: "A-T-0001", State: "done"}
	note := Note{Data: map[string]any{"status": "done", "closed_by": "agent:self", "closed_at": "2026-11-06T00:00:00Z"}}
	enrichWorkMeasurementTask(&task, note, "project")
	if task.ReviewAccepted != nil || task.CommandChecks != nil {
		t.Fatal("closure became acceptance or check evidence")
	}
	note.Data["accepted_by"] = "human:reviewer"
	note.Data["accepted_at"] = "2026-11-06T00:00:00Z"
	note.Body = "## Verification\n\n| Covers | Check | Result | Notes |\n| --- | --- | --- | --- |\n| A1 | command: go test ./cmd/tusker | pass | observed |\n"
	enrichWorkMeasurementTask(&task, note, "project")
	if task.ReviewAccepted == nil || !*task.ReviewAccepted || task.CommandChecks == nil || !*task.CommandChecks {
		t.Fatal("durable acceptance/check evidence ignored")
	}
}

func TestWorkMeasurementCommandMarkdownPrivateSources(t *testing.T) {
	r := wmTestReport(wmTestUsage("u", "delta", 1))
	r.Tasks[0].Sources = []WorkMeasurementSource{{File: "/Users/private/person/repo/task.md", EventID: "e"}}
	r.Tasks[0].Diagnostics = []string{"unavailable /Users/private/person/repo/secret.txt"}
	r.Tasks[0].Attempts[0].Usage[0].TotalTokens.Sources = []WorkMeasurementSource{{File: "/Users/private/person/transcript.jsonl"}}
	out := renderWorkMeasurementMarkdown(r)
	if strings.Contains(out, "/Users/") {
		t.Fatalf("private paths leaked: %s", out)
	}
	if !strings.Contains(out, "task.md") || !strings.Contains(out, "[ref ") {
		t.Fatal("safe drill-down references missing")
	}
}

func TestWorkMeasurementCommandDefaultRegisteredIdentity(t *testing.T) {
	vault := automationTestVault(t)
	mustRunPickupTest(t, Args{"vault": vault, "quiet": "true", "epic": "APP", "title": "Registered identity", "risk": "low", "owned-paths": "src", "v7": "true"}, newV7Task)
	label, err := resolveV7ProjectID(vault)
	if err != nil {
		t.Fatal(err)
	}
	selected := "01REGISTEREDUUID"
	if label == selected {
		t.Fatal("fixture must distinguish local label from registry identity")
	}
	store, err := OpenRuntimeStore(DefaultStateRoot())
	if err != nil {
		t.Fatal(err)
	}
	for _, project := range []RegisteredProject{{ProjectID: selected, ProjectKey: "selected", Name: label, RepoRoot: filepath.Dir(vault), VaultRoot: vault}, {ProjectID: "other-uuid", ProjectKey: "other", Name: "other", RepoRoot: t.TempDir(), VaultRoot: filepath.Join(t.TempDir(), ".tusker")}} {
		if err := store.UpsertProject(project); err != nil {
			t.Fatal(err)
		}
		if err := store.UpsertRun(RunStatus{ProjectID: project.ProjectID, RecordID: "APP-T-0001", ItemID: "APP-T-0001", ActiveAttemptID: project.ProjectID + "-attempt"}); err != nil {
			t.Fatal(err)
		}
		if err := store.SaveAttempt(RunAttempt{ProjectID: project.ProjectID, RecordID: "APP-T-0001", ItemID: "APP-T-0001", AttemptID: project.ProjectID + "-attempt", Outcome: "success"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Dir(vault))
	before := wmTreeSnapshot(t, DefaultStateRoot())
	var r WorkMeasurement
	out := captureStdout(t, func() {
		if code, err := run("measure", Args{"tasks": "APP-T-0001", "json": "true"}); err != nil || code != 0 {
			t.Fatalf("measure %d %v", code, err)
		}
	})
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	if r.ProjectID != selected || r.Metrics.Attempts != 1 || r.Tasks[0].Attempts[0].AttemptID != selected+"-attempt" {
		t.Fatalf("registry UUID/isolation lost: %s", out)
	}
	if !reflect.DeepEqual(before, wmTreeSnapshot(t, DefaultStateRoot())) {
		t.Fatal("default registry resolution wrote original runtime state")
	}
	_, explicitID, err := workMeasurementProject(Args{"vault": vault})
	if err != nil || explicitID != selected {
		t.Fatalf("explicit vault identity %q %v", explicitID, err)
	}
}
func TestWorkMeasurementCommandAmbiguousRegistry(t *testing.T) {
	vault := automationTestVault(t)
	store, err := OpenRuntimeStore(DefaultStateRoot())
	if err != nil {
		t.Fatal(err)
	}
	// Raw vault roots remain unique, but canonical aliases can still create an
	// ambiguous identity. Resolve that ambiguity rather than guessing a UUID.
	alias := filepath.Join(t.TempDir(), "vault-alias")
	if err := os.Symlink(vault, alias); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"one", "two"} {
		registeredVault := vault
		if i == 1 {
			registeredVault = alias
		}
		if err := store.UpsertProject(RegisteredProject{ProjectID: id, ProjectKey: id, Name: id, RepoRoot: t.TempDir(), VaultRoot: registeredVault}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := workMeasurementProject(Args{"vault": vault}); err == nil || !strings.Contains(err.Error(), "multiple registered projects") {
		t.Fatalf("ambiguous registry was guessed: %v", err)
	}
}
