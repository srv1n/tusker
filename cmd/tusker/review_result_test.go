package main

import (
	"context"
	"strings"
	"testing"
)

func validStoredReviewResult() ReviewResult {
	return ReviewResult{
		Schema:              reviewResultSchema,
		ProjectID:           "app",
		TaskID:              "APP-T-0001",
		TaskStateRev:        "sha256:task",
		WorkRevision:        1,
		ImplementationSHA:   "abc123",
		AttemptID:           "review-1",
		Actor:               "reviewer:agent",
		Runner:              "codex",
		RunnerProfile:       "review",
		WorkerPolicyFP:      "sha256:" + strings.Repeat("a", 64),
		Covers:              []string{"A1"},
		ProofFingerprint:    "sha256:proof",
		GateFingerprint:     "sha256:gates",
		MaterialFingerprint: "sha256:" + strings.Repeat("b", 64),
		Verdict:             "blocked",
		Blocker:             "infrastructure",
		Summary:             "runner unavailable",
		CreatedAt:           "2026-07-25T10:00:00Z",
	}
}

func TestReviewResultProtocolStoreReplayAndConflict(t *testing.T) {
	store, err := OpenRuntimeStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	result := validStoredReviewResult()
	replay, err := store.SaveReviewResult(result)
	if err != nil || replay {
		t.Fatalf("first save replay=%v err=%v", replay, err)
	}
	replay, err = store.SaveReviewResult(result)
	if err != nil || !replay {
		t.Fatalf("exact replay replay=%v err=%v", replay, err)
	}
	result.Verdict = "pass"
	if _, err := store.SaveReviewResult(result); err == nil {
		t.Fatal("conflicting second verdict accepted")
	}
	result = validStoredReviewResult()
	result.CreatedAt = "2026-07-25T11:00:00Z"
	replay, err = store.SaveReviewResult(result)
	if err != nil || !replay {
		t.Fatalf("same verdict with retry timestamp replay=%v err=%v", replay, err)
	}
	result = validStoredReviewResult()
	result.ResultRevision = "sha256:forged"
	if _, err := store.SaveReviewResult(result); err == nil {
		t.Fatal("forged stable revision accepted")
	}
}

func TestPersistedReviewResultRejectsTamperedVerdictAndTimestamp(t *testing.T) {
	result := validStoredReviewResult()
	result.CreatedAt = "2026-07-25T10:00:00Z"
	result.ResultRevision = reviewResultFingerprint(result)
	if err := validatePersistedReviewResult(result); err != nil {
		t.Fatalf("valid stored result rejected: %v", err)
	}
	for _, mutate := range []func(*ReviewResult){
		func(r *ReviewResult) { r.Summary = "forged verdict payload" },
		func(r *ReviewResult) { r.CreatedAt = "2026-07-25T11:00:00Z" },
	} {
		tampered := result
		mutate(&tampered)
		if err := validatePersistedReviewResult(tampered); err == nil {
			t.Fatal("tampered persisted result retained authority")
		}
	}
}

func TestPersistedReviewResultV1RemainsAuditOnly(t *testing.T) {
	legacy := validStoredReviewResult()
	legacy.Schema = reviewResultSchemaV1
	legacy.WorkerPolicyFP = ""
	legacy.CreatedAt = "" // v1 did not sign a timestamp.
	legacy.ResultRevision = reviewResultFingerprint(legacy)
	if err := validatePersistedReviewResult(legacy); err != nil {
		t.Fatalf("valid legacy result became unreadable: %v", err)
	}
	legacy.CreatedAt = "2026-07-25T11:00:00Z"
	if err := validatePersistedReviewResult(legacy); err != nil {
		t.Fatalf("v1 timestamp should remain non-authoritative audit metadata: %v", err)
	}
}

func TestReviewResultPolicyFieldMatchesAuthoritySchema(t *testing.T) {
	v3 := validStoredReviewResult()
	v3.WorkerPolicyFP = ""
	if err := normalizeReviewResult(&v3); err == nil {
		t.Fatal("v3 review result without worker policy authenticated")
	}
	v2 := validStoredReviewResult()
	v2.Schema = reviewResultSchemaV2
	if err := normalizeReviewResult(&v2); err == nil {
		t.Fatal("non-authoritative v2 review result carried a worker policy")
	}
	v2.WorkerPolicyFP = ""
	v2.RunnerProfile = ""
	if err := normalizeReviewResult(&v2); err != nil {
		t.Fatalf("generic authority-less v2 typed transport rejected: %v", err)
	}
	v3 = validStoredReviewResult()
	v3.RunnerProfile = ""
	if err := normalizeReviewResult(&v3); err == nil {
		t.Fatal("v3 review result without an exact runner profile authenticated")
	}
}

func TestReviewResultProtocolSavedResultSuppressesDuplicateReviewDispatch(t *testing.T) {
	vault := automationTestVault(t)
	mustRunPickupTest(t, Args{"vault": vault, "quiet": "true", "epic": "APP", "title": "Typed review duplicate", "risk": "low", "priority": "p0", "owned-paths": "src", "v7": "true"}, newV7Task)
	setAutomationV7TaskFields(t, vault, "APP-T-0001", map[string]any{"status": "review", "readiness": "waiting_on_review", "next_owner": "reviewer", "source_sha": "abc123", "work_revision": 2})
	project := registerAutomationTestProject(t, vault)
	daemon, err := NewDaemon(DefaultStateRoot())
	if err != nil {
		t.Fatal(err)
	}
	defer daemon.Close()
	result := validStoredReviewResult()
	result.ProjectID = project.ProjectID
	result.WorkRevision = 2
	result.AttemptID = "review-1"
	// Machine and infrastructure blocks are retryable and never suppress.
	result.Blocker = "human"
	// Suppression is snapshot-exact: the stored result must name the task's
	// current state_rev, the same pin a real reviewer records at submit time.
	note, err := resolveV7Note(vault, "APP-T-0001", "task")
	if err != nil {
		t.Fatal(err)
	}
	result.TaskStateRev = stringField(note.Data, "state_rev")
	if _, err := daemon.store.SaveReviewResult(result); err != nil {
		t.Fatal(err)
	}
	if err := daemon.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	run := latestRunForRecord(t, daemon.store, project.ProjectID, "APP-T-0001")
	if run.Lane != runLaneReview || run.AttemptOutcome != string(AttemptOutcomeSucceeded) || run.LeaseState != string(LeaseStateReleased) || run.ActiveAttemptID != "" {
		t.Fatalf("saved typed result did not suppress review redispatch: %#v", run)
	}
	if run.LastError != "typed review result recorded; awaiting review reactor" {
		t.Fatalf("unexpected result hold reason: %q", run.LastError)
	}
	attempts, err := daemon.store.ListAttemptsForRun(project.ProjectID, "APP-T-0001")
	if err != nil {
		t.Fatal(err)
	}
	if len(attempts) != 0 {
		t.Fatalf("saved typed result dispatched an unnecessary reviewer: %#v", attempts)
	}
}
