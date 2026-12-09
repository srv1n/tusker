package main

import (
	"os"
	"testing"
	"time"
)

// TestDigestReadsAndArchiveRaisesStaleEscalations pins that `tusker digest`
// only reports: a stale unacknowledged escalation keeps its severity until
// `tusker archive` raises it.
func TestDigestReadsAndArchiveRaisesStaleEscalations(t *testing.T) {
	stateRoot := t.TempDir()
	if err := os.Chmod(stateRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TUSKER_STATE_ROOT", stateRoot)
	vault := pickupV7TestVault(t)
	writeDigestTask(t, vault, "APP-T-0001", "Stale task", "ready", "medium", "pending", "")
	writeEscalationNotificationsConfig(t, vault, false)
	esc, _, err := createV7Escalation(vault, escalationCreateRequest{
		Severity: "P2", TaskID: "APP-T-0001", Description: "old unacked escalation",
		Source: "runner", Reason: "system_error", Actor: "agent:test", ValidateTask: true,
		Now: time.Now().UTC().Add(-30 * 24 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	id := stringField(esc.Data, "id")
	before, err := os.ReadFile(esc.AbsolutePath)
	if err != nil {
		t.Fatal(err)
	}

	captureStdout(t, func() {
		if err := digestCmd(Args{"vault": vault}); err != nil {
			t.Fatalf("digest: %v", err)
		}
	})
	after, err := os.ReadFile(esc.AbsolutePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatalf("digest rewrote %s:\n%s", id, after)
	}

	captureStdout(t, func() {
		if err := archiveCmd(Args{"vault": vault}); err != nil {
			t.Fatalf("archive: %v", err)
		}
	})
	raised, err := resolveV7Note(vault, id, "escalation")
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "P1", stringField(raised.Data, "severity"), "archive raises a stale escalation")
	assertEqual(t, "P2", stringField(raised.Data, "stale_bumped_from"), "bump records the old severity")
}
