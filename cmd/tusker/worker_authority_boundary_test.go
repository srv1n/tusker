package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorkerEnvironmentStripsDaemonAuthority(t *testing.T) {
	env := workerEnvironment([]string{
		"PATH=/bin", "TUSKER_STATE_ROOT=/daemon", "TUSKER_FIXTURE_STATE_ROOT=/fixture",
		"TUSKER_DAEMON_TOKEN=secret", "TUSKER_COMPLETION_KEY=secret", "SAFE=value",
	})
	for _, forbidden := range []string{"TUSKER_STATE_ROOT=", "TUSKER_FIXTURE_STATE_ROOT=", "TUSKER_DAEMON_", "TUSKER_COMPLETION_"} {
		for _, entry := range env {
			if len(entry) >= len(forbidden) && entry[:len(forbidden)] == forbidden {
				t.Fatalf("worker inherited daemon authority %q", entry)
			}
		}
	}
}

func TestReviewProposalRequiresCompleteSingleRawLogMarker(t *testing.T) {
	p := reviewProposal{Schema: reviewProposalSchema, AttemptID: "a"}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := reviewProposalFromRawLog([]byte(reviewProposalMarker + string(raw))); err != nil || found {
		t.Fatalf("partial marker must not be harvested: found=%t err=%v", found, err)
	}
	if _, found, err := reviewProposalFromRawLog([]byte(reviewProposalMarker + string(raw) + "\n" + reviewProposalMarker + `{"schema":"other"}` + "\n")); err == nil || found {
		t.Fatalf("conflicting markers must be rejected: found=%t err=%v", found, err)
	}
	if _, found, err := scanReviewProposalLog(strings.NewReader(reviewProposalMarker + string(raw) + "\n" + reviewProposalMarker + `{"schema":"other"}`)); err == nil || found {
		t.Fatalf("unterminated trailing marker must reject the complete earlier marker: found=%t err=%v", found, err)
	}
	got, found, err := reviewProposalFromRawLog([]byte(reviewProposalMarker + string(raw) + "\n" + reviewProposalMarker + string(raw) + "\n"))
	if err != nil || !found || got.AttemptID != p.AttemptID {
		t.Fatalf("identical replay markers must be idempotent: %#v found=%t err=%v", got, found, err)
	}
	wrapped, _ := json.Marshal(map[string]any{"type": "item.completed", "item": map[string]any{"command": "tusker review", "aggregated_output": reviewProposalMarker + string(raw) + "\n"}})
	got, found, err = scanReviewProposalLog(strings.NewReader(string(wrapped) + "\n"))
	if err != nil || !found || got.AttemptID != p.AttemptID {
		t.Fatalf("codex command output marker was not harvested: %#v found=%t err=%v", got, found, err)
	}
}

func TestFrozenReviewProposalLogTreatsAbsenceAsNoProposalAndRejectsSymlink(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.raw.log")
	if proposal, present, err := readFrozenReviewProposalLog(missing); err != nil || present || proposal.Schema != "" {
		t.Fatalf("missing raw log must be no proposal: proposal=%#v present=%t err=%v", proposal, present, err)
	}
	path := filepath.Join(t.TempDir(), "attempt.raw.log")
	if err := os.Symlink(missing, path); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, _, err := readFrozenReviewProposalLog(path); err == nil {
		t.Fatal("symlinked raw log must be rejected")
	}
}

func TestNilStoreCannotAuthenticateCompletionAuthority(t *testing.T) {
	if verifyCompletionReceiptAuthorityWithStore(t.TempDir(), completionReceipt{}, completionGitTreeEntry{}, nil, true) {
		t.Fatal("caller environment must not select a completion trust store")
	}
}

func TestReviewProposalDaemonLifecycleBoundary(t *testing.T) {
	slowTest(t)
	t.Run("daemon claim preserves execute parent across review retries", func(t *testing.T) {
		project, daemon, wfFile, run := reviewProposalDaemonFixture(t)
		defer daemon.Close()
		note, err := resolveV7Note(filepath.Dir(wfFile.Path), run.RecordID, "task")
		if err != nil {
			t.Fatal(err)
		}
		if err := daemon.store.SaveAttempt(RunAttempt{AttemptID: "prior-review", ProjectID: project.ProjectID, RecordID: run.RecordID, Lane: runLaneReview, WorkRevision: run.WorkRevision, Outcome: string(AttemptOutcomeSucceeded)}); err != nil {
			t.Fatal(err)
		}
		parent, err := daemonReviewImplementationAttempt(daemon.store, filepath.Dir(wfFile.Path), run, note)
		if err != nil || parent.AttemptID != "execute-boundary" {
			t.Fatalf("review retry selected parent=%#v err=%v", parent, err)
		}
		claimRun := run
		claimRun.LeaseState, claimRun.LeaseOwner, claimRun.ActiveAttemptID = string(LeaseStateUnclaimed), "", ""
		claimRun.AttemptCount = 0
		if err := daemon.store.UpsertRun(claimRun); err != nil {
			t.Fatal(err)
		}
		claim, err := newRunOwnershipService(daemon.store).claimExistingWithAuthorization(claimRun, "daemon-review-retry", RunAuthorization{Source: "daemon_auto", Actor: "daemon", Trigger: "poll", ProjectAutomationEnabled: true}, RunAttempt{AttemptID: "daemon-review-retry", Lane: runLaneReview, ParentAttemptID: parent.AttemptID, WorkspacePath: run.WorkspacePath})
		if err != nil || !claim.Claimed {
			t.Fatalf("daemon review claim failed: claim=%#v err=%v", claim, err)
		}
		attempts, err := daemon.store.ListAttemptsForRun(project.ProjectID, run.RecordID)
		if err != nil {
			t.Fatal(err)
		}
		for _, attempt := range attempts {
			if attempt.AttemptID == "daemon-review-retry" && attempt.ParentAttemptID == "execute-boundary" {
				return
			}
		}
		t.Fatalf("daemon review retry did not persist execute parent: %#v", attempts)
	})

	t.Run("missing or mismatched execute parent is rejected", func(t *testing.T) {
		_, daemon, wfFile, run := reviewProposalDaemonFixture(t)
		defer daemon.Close()
		original, err := resolveV7Note(filepath.Dir(wfFile.Path), run.RecordID, "task")
		if err != nil {
			t.Fatal(err)
		}
		originalSource := stringField(original.Data, "source_sha")
		setAutomationV7TaskFields(t, filepath.Dir(wfFile.Path), run.RecordID, map[string]any{"work_revision": run.WorkRevision + 1})
		note, err := resolveV7Note(filepath.Dir(wfFile.Path), run.RecordID, "task")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := daemonReviewImplementationAttempt(daemon.store, filepath.Dir(wfFile.Path), run, note); err == nil {
			t.Fatal("daemon review accepted a missing execute parent")
		}
		setAutomationV7TaskFields(t, filepath.Dir(wfFile.Path), run.RecordID, map[string]any{"work_revision": run.WorkRevision, "source_sha": "mismatched-source"})
		note, err = resolveV7Note(filepath.Dir(wfFile.Path), run.RecordID, "task")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := daemonReviewImplementationAttempt(daemon.store, filepath.Dir(wfFile.Path), run, note); err == nil {
			t.Fatal("daemon review accepted a mismatched execute parent")
		}
		setAutomationV7TaskFields(t, filepath.Dir(wfFile.Path), run.RecordID, map[string]any{"source_sha": originalSource, "owned_paths": []string{"narrowed"}})
		note, err = resolveV7Note(filepath.Dir(wfFile.Path), run.RecordID, "task")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := daemonReviewImplementationAttempt(daemon.store, filepath.Dir(wfFile.Path), run, note); err == nil {
			t.Fatal("daemon review accepted a changed declared material scope")
		}
	})

	t.Run("live marker is not durable", func(t *testing.T) {
		project, daemon, wfFile, run := reviewProposalDaemonFixture(t)
		defer daemon.Close()
		if _, _, err := daemon.reconcileRun(context.Background(), project, wfFile, run); err != nil {
			t.Fatal(err)
		}
		assertReviewResultCount(t, daemon.store, project.ProjectID, 0)
	})

	t.Run("zero exit saves exactly once", func(t *testing.T) {
		project, daemon, wfFile, run := reviewProposalDaemonFixture(t)
		defer daemon.Close()
		if err := writeRunnerStatusFile(run.StatusPath, 0); err != nil {
			t.Fatal(err)
		}
		updated, changed, err := daemon.reconcileRun(context.Background(), project, wfFile, run)
		if err != nil {
			t.Fatal(err)
		}
		if !changed || updated.LeaseState != string(LeaseStateReleased) || updated.AttemptOutcome != string(AttemptOutcomeSucceeded) {
			t.Fatalf("terminal proposal did not release a successful review run: %#v", updated)
		}
		assertReviewResultCount(t, daemon.store, project.ProjectID, 1)
		rows, err := daemon.store.ListReviewResults(project.ProjectID)
		if err != nil {
			t.Fatal(err)
		}
		if rows[0].Result.Schema != reviewResultSchemaV2 || rows[0].Result.WorkerPolicyFP != "" {
			t.Fatalf("review results carry no worker-policy authority: %#v", rows[0].Result)
		}
		if _, _, err := daemon.reconcileRun(context.Background(), project, wfFile, run); err != nil {
			t.Fatal(err)
		}
		assertReviewResultCount(t, daemon.store, project.ProjectID, 1)
	})

	t.Run("nonzero exit never saves", func(t *testing.T) {
		project, daemon, wfFile, run := reviewProposalDaemonFixture(t)
		defer daemon.Close()
		if err := writeRunnerStatusFile(run.StatusPath, 7); err != nil {
			t.Fatal(err)
		}
		if _, _, err := daemon.reconcileRun(context.Background(), project, wfFile, run); err != nil {
			t.Fatal(err)
		}
		assertReviewResultCount(t, daemon.store, project.ProjectID, 0)
	})

	t.Run("raw log overflow never saves", func(t *testing.T) {
		project, daemon, wfFile, run := reviewProposalDaemonFixture(t)
		defer daemon.Close()
		if err := writeRunnerStatusFileWithOutcome(
			run.StatusPath,
			completionAuthoritativeRawLogOverflowExitCode,
			AttemptOutcomeFailed,
			"completion-authoritative raw log exceeded byte limit",
			0,
		); err != nil {
			t.Fatal(err)
		}
		updated, _, err := daemon.reconcileRun(context.Background(), project, wfFile, run)
		if err != nil {
			t.Fatal(err)
		}
		if updated.AttemptOutcome == string(AttemptOutcomeSucceeded) ||
			!strings.Contains(updated.LastError, "raw log exceeded") {
			t.Fatalf("overflow did not remain a terminal failed transport: %#v", updated)
		}
		assertReviewResultCount(t, daemon.store, project.ProjectID, 0)
	})

	t.Run("conflicting markers park only this run", func(t *testing.T) {
		project, daemon, wfFile, run := reviewProposalDaemonFixture(t)
		defer daemon.Close()
		raw, err := readText(run.RawLogPath)
		if err != nil {
			t.Fatal(err)
		}
		var first reviewProposal
		payload := strings.TrimPrefix(strings.TrimSpace(raw), reviewProposalMarker)
		if err := json.Unmarshal([]byte(payload), &first); err != nil {
			t.Fatal(err)
		}
		second := first
		second.Result.Summary = "different authority"
		secondRaw, err := json.Marshal(second)
		if err != nil {
			t.Fatal(err)
		}
		if err := writeText(run.RawLogPath, raw+reviewProposalMarker+string(secondRaw)+"\n"); err != nil {
			t.Fatal(err)
		}
		if err := writeRunnerStatusFile(run.StatusPath, 0); err != nil {
			t.Fatal(err)
		}
		updated, changed, err := daemon.reconcileRun(context.Background(), project, wfFile, run)
		if err != nil {
			t.Fatal(err)
		}
		if !changed || updated.LeaseState != string(LeaseStateParkedNoProgress) || updated.AttemptOutcome != string(AttemptOutcomeBlocked) {
			t.Fatalf("conflicting proposal was not contained to a local park: %#v", updated)
		}
		assertReviewResultCount(t, daemon.store, project.ProjectID, 0)
	})
}

func reviewProposalDaemonFixture(t *testing.T) (RegisteredProject, *Daemon, WorkflowFile, RunStatus) {
	t.Helper()
	vault := automationTestVault(t)
	repo := filepath.Dir(vault)
	initializeOrchestrationGitRepo(t, repo)
	runGitDir(t, repo, "add", filepath.Base(vault)+"/.gitignore", filepath.Base(vault)+"/SKILL.md", filepath.Base(vault)+"/WORKFLOW.md")
	runGitDir(t, repo, "commit", "-m", "fixture controls")
	if err := os.MkdirAll(filepath.Join(repo, "owned"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "owned", "implementation.go"), []byte("package owned\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitDir(t, repo, "add", "owned/implementation.go")
	runGitDir(t, repo, "commit", "-m", "implementation")
	facts, err := captureGitBranchFacts(repo, "main", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	material, err := workspaceTreeStateHashForPaths(repo, []string{"owned"})
	if err != nil {
		t.Fatal(err)
	}
	mustRunPickupTest(t, Args{"vault": vault, "quiet": "true", "epic": "APP", "title": "Review proposal boundary", "risk": "low", "priority": "p0", "owned-paths": "src", "v7": "true"}, newV7Task)
	setAutomationV7TaskFields(t, vault, "APP-T-0001", map[string]any{"status": "review", "readiness": "waiting_on_review", "next_owner": "reviewer", "source_sha": facts.Head, "work_revision": 2, "owned_paths": []string{"owned"}})
	project := registerAutomationTestProject(t, vault)
	configureCompletionWorkerProfilesForTest(t, vault)
	wfFile, err := loadWorkflow(vault)
	if err != nil {
		t.Fatal(err)
	}
	note, err := resolveV7Note(vault, "APP-T-0001", "task")
	if err != nil {
		t.Fatal(err)
	}
	// Runs carry no worker-policy fingerprints (D2): any harness may review.
	reviewProfile := struct{ Name string }{Name: "review-frontier"}
	executePolicyFP, reviewPolicyFP := "", ""
	proof, gates, err := reviewObjectiveSnapshots(vault, note)
	if err != nil {
		t.Fatal(err)
	}
	daemon, err := NewDaemon(DefaultStateRoot())
	if err != nil {
		t.Fatal(err)
	}
	attemptID := "review-boundary"
	runDir := filepath.Join(daemon.stateRoot, "runs", project.ProjectKey, "APP-T-0001")
	if err := ensureDir(runDir); err != nil {
		daemon.Close()
		t.Fatal(err)
	}
	rawLogPath := filepath.Join(runDir, "review-boundary.raw.log")
	statusPath := filepath.Join(runDir, "review-boundary.status.json")
	run := RunStatus{
		ProjectID: project.ProjectID, RecordID: "APP-T-0001", ItemID: "APP-T-0001",
		Runner: string(RunnerCodexExec), RunnerProfile: reviewProfile.Name, RunnerHarness: string(RunnerCodexExec),
		WorkerPolicyFP: reviewPolicyFP, ExecutePolicyFP: executePolicyFP,
		Lane: runLaneReview, LeaseState: string(LeaseStateRunning), LeaseOwner: attemptID,
		ActiveAttemptID: attemptID, WorkRevision: 2, WorkspacePath: repo,
		RawLogPath: rawLogPath, StatusPath: statusPath, AttemptCount: 1, LeaseGeneration: 1,
	}
	parentID := "execute-boundary"
	if err := daemon.store.SaveAttempt(RunAttempt{AttemptID: parentID, ProjectID: project.ProjectID, RecordID: run.RecordID, ItemID: run.ItemID, Runner: run.Runner, Lane: runLaneExecute, WorkerPolicyFP: executePolicyFP, WorkRevision: run.WorkRevision, WorkspacePath: repo, Outcome: string(AttemptOutcomeSucceeded), EndState: RunEndState{Schema: "tusker.run-end-state/v2", HeadSHA: facts.Head, WorktreePath: repo, MaterialFingerprint: material, MaterialScope: []string{"owned"}}}); err != nil {
		daemon.Close()
		t.Fatal(err)
	}
	if err := daemon.store.SaveAttempt(RunAttempt{AttemptID: attemptID, ProjectID: project.ProjectID, RecordID: run.RecordID, ItemID: run.ItemID, Runner: run.Runner, Lane: runLaneReview, WorkerPolicyFP: reviewPolicyFP, WorkRevision: run.WorkRevision, WorkspacePath: run.WorkspacePath, ParentAttemptID: parentID}); err != nil {
		daemon.Close()
		t.Fatal(err)
	}
	if err := daemon.store.UpsertRun(run); err != nil {
		daemon.Close()
		t.Fatal(err)
	}
	if err := daemon.store.SaveRunAuthorization(RunAuthorization{ProjectID: project.ProjectID, RecordID: run.RecordID, LeaseGeneration: run.LeaseGeneration, Source: "daemon_auto", Actor: "agent:implementer", Trigger: "execute", ProjectAutomationEnabled: true}); err != nil {
		daemon.Close()
		t.Fatal(err)
	}
	result := ReviewResult{
		// Workers know the canonical vault identity, never the daemon's private
		// registry row ID. The authority boundary validates then normalizes it.
		Schema: reviewResultSchemaV2, ProjectID: v7ProjectID(vault), TaskID: run.RecordID,
		TaskStateRev: stringField(note.Data, "state_rev"), WorkRevision: run.WorkRevision,
		ImplementationSHA: facts.Head, AttemptID: attemptID,
		Actor:  reviewerActorForNote(wfFile.Data.Reviewer.Actor, note),
		Covers: []string{}, ProofFingerprint: proof, GateFingerprint: gates, MaterialFingerprint: material,
		Verdict: "changes_requested", Summary: "actionable", Findings: []string{completionTestFinding(material, "F-BOUNDARY", "fix acceptance")},
		CreatedAt: "2026-07-25T10:00:00Z",
	}
	raw, err := json.Marshal(reviewProposal{Schema: reviewProposalSchema, AttemptID: attemptID, Result: result})
	if err != nil {
		daemon.Close()
		t.Fatal(err)
	}
	if err := writeText(rawLogPath, reviewProposalMarker+string(raw)+"\n"); err != nil {
		daemon.Close()
		t.Fatal(err)
	}
	if err := os.Chmod(rawLogPath, 0o600); err != nil {
		daemon.Close()
		t.Fatal(err)
	}
	return project, daemon, wfFile, run
}

func configureCompletionWorkerProfilesForTest(t *testing.T, vault string) {
	t.Helper()
	profiles := map[string]any{
		// The shared automation fixture selects this explicitly named direct
		// profile so these daemon-boundary tests remain self-contained when the
		// project profile map is replaced below.
		"test-emergency-codex-exec": directEmergencyRunnerProfileForTest(),
		"implementation-terra": map[string]any{
			"harness": "codex_exec", "model": "gpt-5.x", "effort": "medium", "permission_preset": "workspace-write-offline",
			"sandbox":   map[string]any{"mode": "workspace-write", "network": false},
			"subagents": map[string]any{"allowed": false, "max_concurrent": 0},
		},
		"reviewer-terra": map[string]any{
			"harness": "codex_exec", "model": "gpt-5.x", "effort": "high", "permission_preset": "read-only",
			"sandbox":   map[string]any{"mode": "read-only", "network": false},
			"subagents": map[string]any{"allowed": false, "max_concurrent": 0},
		},
	}
	for name, profile := range profiles {
		setGlobalProfileForTest(t, name, profile)
	}
	for _, setting := range []struct {
		key   string
		value any
	}{
		{"automation.default_profile", "implementation-terra"},
		{"automation.lane_profiles", map[string]any{runLaneExecute: "implementation-terra", runLaneReview: "reviewer-terra"}},
	} {
		if _, err := setProjectLocalConfigWithReadback(vault, setting.key, setting.value); err != nil {
			t.Fatal(err)
		}
	}
}

func assertReviewResultCount(t *testing.T, store *RuntimeStore, projectID string, want int) {
	t.Helper()
	rows, err := store.ListReviewResults(projectID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != want {
		t.Fatalf("review result count=%d want=%d rows=%#v", len(rows), want, rows)
	}
}

func completionTestFinding(material, id, detail string) string {
	raw, _ := json.Marshal(reviewerFindingRecord{
		Schema: reviewerFindingSchema, ID: id, Kind: "blocking", Acceptance: []string{"A1"},
		Evidence: []string{"review-receipt"}, Consequence: detail,
		ClosureCondition: "re-run the exact acceptance proof", MaterialFingerprint: material,
	})
	return string(raw)
}
