package main

// Real-work lifecycle behavioral tests.
//
// Each test exercises the ordinary product pathway (existing runtime,
// attempt, review, and workspace services) through the supported CLI
// commands. Zero matches is not proof: the required runner reports the
// executed count.

import (
	"encoding/json"
	"strings"
	"testing"
)

func mustParseJSONTest(t *testing.T, output string) map[string]any {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal([]byte(output), &payload); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, output)
	}
	return payload
}

// Shared-checkout route: start where the implementation lives, reconcile the
// binding read-only, then submit. Stale revisions are refused, never
// silently adopted.
func TestRealWorkLifecycleSharedCheckoutReconciliation(t *testing.T) {
	slowTest(t)
	vault, _ := workSessionFixture(t, 1)
	configureWorkSessionMaterialScope(t, vault)
	// The supported shared-checkout route claims from the checkout that
	// holds the implementation instead of a fresh empty worktree.
	if _, err := setProjectLocalConfigWithReadback(vault, "workspace.strategy", "shared"); err != nil {
		t.Fatal(err)
	}
	if err := startWorkSessionTest(t, vault, "APP-T-0001", "agent:implementer"); err != nil {
		t.Fatal(err)
	}
	reconciled := mustParseJSONTest(t, captureStdout(t, func() {
		if err := workReconcileCmd(Args{"vault": vault, "id": "APP-T-0001", "by": "agent:implementer"}); err != nil {
			t.Fatal(err)
		}
	}))
	if reconciled["ok"] != true || reconciled["material_fingerprint"] == "" {
		t.Fatalf("reconcile binding = %#v", reconciled)
	}
	// No execution history is invented by the read-only reconcile.
	store, err := OpenRuntimeStore(DefaultStateRoot())
	if err != nil {
		t.Fatal(err)
	}
	before, _ := store.ListAttemptsForRun(mustProjectIDTest(t, store, "APP-T-0001"), "APP-T-0001")
	_ = store.Close()
	setAutomationV7TaskFields(t, vault, "APP-T-0001", map[string]any{"work_revision": 999})
	if err := workReconcileCmd(Args{"vault": vault, "id": "APP-T-0001", "by": "agent:implementer"}); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("stale revision reconcile = %v", err)
	}
	store, err = OpenRuntimeStore(DefaultStateRoot())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	after, _ := store.ListAttemptsForRun(mustProjectIDTest(t, store, "APP-T-0001"), "APP-T-0001")
	if len(after) != len(before) {
		t.Fatalf("reconcile invented execution history: %d -> %d", len(before), len(after))
	}
}

func mustProjectIDTest(t *testing.T, store *RuntimeStore, recordID string) string {
	t.Helper()
	run, err := store.FindRun(recordID)
	if err != nil || run == nil {
		t.Fatalf("run not found: %s err=%v", recordID, err)
	}
	return run.ProjectID
}

// Cancellation releases ownership and prevents late success; retry preserves
// history in a truthful new attempt.
func TestRealWorkLifecycleCancellationLateResult(t *testing.T) {
	slowTest(t)
	vault, _ := workSessionFixture(t, 1)
	configureWorkSessionMaterialScope(t, vault)
	if err := startWorkSessionTest(t, vault, "APP-T-0001", "agent:a"); err != nil {
		t.Fatal(err)
	}
	captureStdout(t, func() {
		if err := workRealLifecycleCmd(Args{"vault": vault, "id": "APP-T-0001", "by": "agent:a", "reason": "operator stop"}, "cancel"); err != nil {
			t.Fatal(err)
		}
	})
	// Late success after cancellation is refused: the lease is gone.
	if err := workSessionLifecycleCmd(Args{"id": "APP-T-0001", "by": "agent:a", "deliverable": "late", "verification": "A1 pass", "gate-verdicts": "A1=pass"}, "submit"); err == nil {
		t.Fatal("late submit after cancellation succeeded")
	}
	store, err := OpenRuntimeStore(DefaultStateRoot())
	if err != nil {
		t.Fatal(err)
	}
	run, err := store.FindRun("APP-T-0001")
	if err != nil || run == nil {
		t.Fatal(err)
	}
	projectID := run.ProjectID
	before, err := store.ListAttemptsForRun(projectID, run.RecordID)
	_ = store.Close()
	if err != nil || len(before) != 1 {
		t.Fatalf("cancelled history = %#v err=%v", before, err)
	}
	captureStdout(t, func() {
		if err := workRealLifecycleCmd(Args{"vault": vault, "id": "APP-T-0001", "by": "agent:a", "source": "codex"}, "retry"); err != nil {
			t.Fatal(err)
		}
	})
	// Retry while live is refused: cancel first.
	if err := workRealLifecycleCmd(Args{"vault": vault, "id": "APP-T-0001", "by": "agent:a", "source": "codex"}, "retry"); err == nil {
		t.Fatal("retry over a live session succeeded")
	}
	store, err = OpenRuntimeStore(DefaultStateRoot())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	after, err := store.ListAttemptsForRun(projectID, "APP-T-0001")
	if err != nil || len(after) != 2 {
		t.Fatalf("retry history = %#v err=%v", after, err)
	}
	live, err := store.FindRun("APP-T-0001")
	if err != nil || live == nil || live.LeaseOwner != "agent:a" || LeaseState(live.LeaseState) == LeaseStateReleased {
		t.Fatalf("retry did not open a live session: %#v err=%v", live, err)
	}
}
