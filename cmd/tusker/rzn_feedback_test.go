package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRZNVerificationTableRejectedAtAuthoring(t *testing.T) {
	vault := v7DirectTestVault(t)
	bad := "## Verification\n\n| Covers | Check | Result |\n| --- | --- | --- |\n| A4 | command: echo ok | cat | pending |\n"
	body := directAuthoringBodyPath(t, vault, "bad.md", bad)
	args := Args{"vault": vault, "quiet": "true", "title": "Table", "work-level": "standard", "owned-paths": "cmd/tusker", "body-file": body}
	if err := newAuthoredV7Task(args); err == nil || !strings.Contains(err.Error(), "A4") {
		t.Fatalf("creation accepted malformed table: %v", err)
	}
	args["body-file"] = directAuthoringBodyPath(t, vault, "good.md", strings.Replace(bad, "ok | cat", `ok \| cat`, 1))
	if err := newAuthoredV7Task(args); err != nil {
		t.Fatal(err)
	}
	if err := taskUpdateCLICmd(Args{"vault": vault, "id": "TSK-T-0001", "body-file": body, "by": "agent:builder"}); err == nil || !strings.Contains(err.Error(), "A4") {
		t.Fatalf("update accepted malformed table: %v", err)
	}
}

func TestRZNVerificationObservesExternalInputChanges(t *testing.T) {
	root := t.TempDir()
	input := filepath.Join(t.TempDir(), "external-check-input")
	if err := os.WriteFile(input, []byte("pass"), 0600); err != nil {
		t.Fatal(err)
	}
	command := "test \"$(cat " + shellSingleQuote(input) + ")\" = pass"
	if _, err := runV7VerificationCommand(root, command, time.Second, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(input, []byte("fail"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := runV7VerificationCommand(root, command, time.Second, nil); err == nil {
		t.Fatal("unchanged source hid changed external verification input")
	}
}

func TestRZNQuietInteractiveTTL(t *testing.T) {
	now := time.Now().UTC()
	store, run := ownershipStoreFixture(t, "APP-T-QUIET-1")
	run.LeaseState, run.LeaseOwner, run.LeaseGeneration = string(LeaseStateClaimed), "agent:editor", 1
	run.LeaseExpiresAt = now.Add(-25 * time.Hour).Format(time.RFC3339)
	run.HandRun, run.ProcessPID, run.ProcessPGID = true, 99999999, 99999999
	if err := store.UpsertRun(run); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE runs SET hand_run = 1 WHERE project_id = ? AND record_id = ?`, run.ProjectID, run.RecordID); err != nil {
		t.Fatal(err)
	}
	if liveness, blocking := holderLiveness(run, now); blocking || liveness != "quiet_interactive_expired" {
		t.Fatalf("expired holder: %s %v", liveness, blocking)
	}
	if changed, err := store.ReclaimExpiredRunLease(run.ProjectID, run.RecordID, now, defaultRunLeaseTTL, "quiet TTL"); err != nil || !changed {
		t.Fatalf("reclaim: %v %v", changed, err)
	}
	after, err := store.FindRunScoped(run.ProjectID, run.RecordID)
	if err != nil || after.LeaseState != string(LeaseStateReleased) || after.LeaseOwner != "" {
		t.Fatalf("expired session not released: %#v %v", after, err)
	}
	run.ProcessPID, run.ProcessPGID = os.Getpid(), 0
	if quietInteractiveLeaseExpired(run, now) {
		t.Fatal("live process expired")
	}
	if actual, ok := processStartTime(os.Getpid()); ok {
		run.ProcessStartedAt = actual
		if quietInteractiveLeaseExpired(run, now) {
			t.Fatal("matching live identity expired")
		}
		run.ProcessStartedAt = "1900-01-01T00:00:00Z"
		if !quietInteractiveLeaseExpired(run, now) {
			t.Fatal("unrelated reused PID kept quiet lease alive")
		}
	}
}

func TestRZNMissingRustModuleRemedy(t *testing.T) {
	slowTest(t)
	vault, _, _ := adoptFixture(t, "APP-T-0001", map[string]any{"owned_paths": []string{"ingest.rs", "submitted.txt"}})
	if err := os.Mkdir(filepath.Join(v7RepoRoot(vault), "ingest"), 0700); err != nil {
		t.Fatal(err)
	}
	reason := doneRefusalRemedy(vault, "APP-T-0001", "agent:builder", "declared material scope path is unreadable or missing: ingest.rs")
	if !strings.Contains(reason, "--owned-paths 'ingest,submitted.txt'") {
		t.Fatal(reason)
	}
}
