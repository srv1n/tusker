package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// adoptFixture builds the Devin-style environment the recovery action exists
// for: a registered checkout that is a real git repository, holding a task
// whose work already exists on disk, with no implementation claim and no
// native conversation ID anywhere in the environment.
func adoptFixture(t *testing.T, taskID string, extra map[string]any) (vault string, store *RuntimeStore, project RegisteredProject) {
	t.Helper()
	// Devin sessions have no native conversation id; adoption must not
	// require one. Clear every host marker the authoring context reads.
	for _, key := range []string{
		"CODEX_SESSION_ID", "CODEX_THREAD_ID", "CLAUDE_SESSION_ID",
		"CLAUDE_CODE_SESSION_ID", "CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT",
		"CHISEL_SESSION_DB", "TUSKER_ATTEMPT_ID",
	} {
		t.Setenv(key, "")
	}
	vault, store, project = authorityFixture(t)
	repo := v7RepoRoot(vault)
	runGitDir(t, repo, "init", "-q")
	runGitDir(t, repo, "config", "user.email", "test@example.com")
	runGitDir(t, repo, "config", "user.name", "Adopt Test")
	if err := writeText(filepath.Join(repo, "submitted.txt"), "already-implemented\n"); err != nil {
		t.Fatal(err)
	}
	runGitDir(t, repo, "add", "submitted.txt")
	runGitDir(t, repo, "commit", "-m", "implementation already present")
	head, _ := gitRevParse(repo, "HEAD")

	fields := map[string]any{
		"status": "ready", "readiness": "ready",
		"proof_required": []string{"command"},
		"source_sha":     head, "work_revision": 1,
		"owned_paths": []string{"submitted.txt"},
	}
	for k, v := range extra {
		fields[k] = v
	}
	writeDirectTask(t, vault, taskID, stringField(fields, "wave"), fields)
	rewriteTaskFile(t, vault, taskID, func(data map[string]any, body string) (map[string]any, string) {
		body = directDispatchableTaskBody(taskID)
		rows := parseV7VerificationRows(body)
		rows[0].Check, rows[0].Result, rows[0].Notes = "command: test -f submitted.txt", "pending", ""
		data["proof_status"] = "pending"
		return data, replaceSection(body, "## Verification", renderV7VerificationTable(rows))
	})
	return vault, store, project
}

func adoptRun(t *testing.T, vault string, store *RuntimeStore, projectID, taskID, actor string) serveRecoveryResult {
	t.Helper()
	result, err := adoptCompletedWork(vault, store, projectID, taskID, actor, 3, time.Now().UTC())
	if err != nil {
		t.Fatalf("adoptCompletedWork(%s): %v", actor, err)
	}
	return result
}

func adoptStatus(t *testing.T, vault, taskID string) map[string]any {
	t.Helper()
	return walkthroughNote(t, vault, taskID).Data
}

func TestAdoptCompletedWorkObjectiveCloseDevinSession(t *testing.T) {
	slowTest(t)
	vault, store, project := adoptFixture(t, "APP-T-0001", nil)

	result := adoptRun(t, vault, store, project.ProjectID, "APP-T-0001", "human:sarav")
	if !result.OK || !result.Admitted || result.Refused {
		t.Fatalf("unexpected result %+v", result)
	}
	if result.Action != "adopt_completed" || result.TaskID != "APP-T-0001" {
		t.Fatalf("unexpected result identity %+v", result)
	}
	if result.Lane != "" {
		t.Fatalf("objective close must leave lane empty, got %q", result.Lane)
	}
	if result.Reason != "Checks passed. The task is complete." {
		t.Fatalf("unexpected reason %q", result.Reason)
	}
	data := adoptStatus(t, vault, "APP-T-0001")
	if stringField(data, "status") != "done" {
		t.Fatalf("status = %q", stringField(data, "status"))
	}
	if stringField(data, "implementation_source") != "external/unknown" {
		t.Fatalf("implementation_source = %q", stringField(data, "implementation_source"))
	}
	if stringField(data, "adopted_by") != "human:sarav" || stringField(data, "adopted_at") == "" {
		t.Fatalf("adoption marker incomplete: %v", data)
	}
	// No fabricated provenance.
	for _, key := range []string{"provider", "conversation_id", "attempt_id", "implementer", "implementation_attempt"} {
		if _, ok := data[key]; ok {
			t.Fatalf("fabricated provenance field %s present", key)
		}
	}
	if parseV7VerificationRows(walkthroughNote(t, vault, "APP-T-0001").Body)[0].Result != "pass" {
		t.Fatal("verification row was not executed to pass")
	}
}

func TestAdoptCompletedWorkIndependentReviewQueued(t *testing.T) {
	slowTest(t)
	vault, store, project := adoptFixture(t, "APP-T-0001", map[string]any{
		"proof_required": []any{"command", "independent_review"},
	})

	result := adoptRun(t, vault, store, project.ProjectID, "APP-T-0001", "human:sarav")
	if !result.OK || !result.Admitted {
		t.Fatalf("unexpected result %+v", result)
	}
	if result.Lane != runLaneReview {
		t.Fatalf("lane = %q, want %q", result.Lane, runLaneReview)
	}
	if result.Reason != "Checks passed. Independent review is next." {
		t.Fatalf("unexpected reason %q", result.Reason)
	}
	data := adoptStatus(t, vault, "APP-T-0001")
	if stringField(data, "status") != "review" {
		t.Fatalf("status = %q, want review", stringField(data, "status"))
	}
	if stringField(data, "implementation_source") != "external/unknown" {
		t.Fatalf("implementation_source = %q", stringField(data, "implementation_source"))
	}
}

func TestAdoptCompletedWorkIdempotentReplay(t *testing.T) {
	slowTest(t)
	vault, store, project := adoptFixture(t, "APP-T-0001", nil)

	first := adoptRun(t, vault, store, project.ProjectID, "APP-T-0001", "human:sarav")
	if !first.Admitted {
		t.Fatalf("first adoption must be admitted: %+v", first)
	}
	before := adoptStatus(t, vault, "APP-T-0001")

	second := adoptRun(t, vault, store, project.ProjectID, "APP-T-0001", "human:sarav")
	if !second.OK || second.Admitted || second.Refused {
		t.Fatalf("second adoption must be ok without admission: %+v", second)
	}
	if second.Reason != "Checks passed. The task is complete." {
		t.Fatalf("unexpected reason %q", second.Reason)
	}
	after := adoptStatus(t, vault, "APP-T-0001")
	if stringField(before, "state_rev") != stringField(after, "state_rev") {
		t.Fatal("idempotent replay wrote a new state_rev")
	}
	directive, err := store.RunDirective(project.ProjectID, "APP-T-0001")
	if err != nil {
		t.Fatal(err)
	}
	if directive != nil && directive.State == "queued" {
		t.Fatal("idempotent replay queued a duplicate directive")
	}
}

func TestAdoptCompletedWorkReplayRerunsStaleReceipts(t *testing.T) {
	slowTest(t)
	vault, store, project := adoptFixture(t, "APP-T-0001", nil)
	if first := adoptRun(t, vault, store, project.ProjectID, "APP-T-0001", "agent:devin"); first.Lane != runLaneReview {
		t.Fatalf("expected review-only adoption, got %+v", first)
	}
	if err := writeText(filepath.Join(v7RepoRoot(vault), "submitted.txt"), "changed after review\n"); err != nil {
		t.Fatal(err)
	}
	if missing := v7VerificationReceiptRequirementMissing(vault, walkthroughNote(t, vault, "APP-T-0001")); missing == "" {
		t.Fatal("fixture: changing an owned file must invalidate the receipt")
	}
	if again := adoptRun(t, vault, store, project.ProjectID, "APP-T-0001", "agent:devin"); !again.OK || again.Lane != runLaneReview {
		t.Fatalf("agent replay must stay in review, got %+v", again)
	}
	if missing := v7VerificationReceiptRequirementMissing(vault, walkthroughNote(t, vault, "APP-T-0001")); missing != "" {
		t.Fatalf("replay over stale proof must rerun checks, still missing: %s", missing)
	}
}

func TestCloseRerunsProofThatWentStaleInReview(t *testing.T) {
	slowTest(t)
	vault, store, project := adoptFixture(t, "APP-T-0001", nil)
	if first := adoptRun(t, vault, store, project.ProjectID, "APP-T-0001", "agent:devin"); first.Lane != runLaneReview {
		t.Fatalf("expected review-only adoption, got %+v", first)
	}
	if err := writeText(filepath.Join(v7RepoRoot(vault), "submitted.txt"), "changed after review\n"); err != nil {
		t.Fatal(err)
	}
	if rows := serveAcceptanceRowsMarkingStale(vault, walkthroughNote(t, vault, "APP-T-0001")); len(rows) == 0 || rows[0].Proof != "stale" {
		t.Fatalf("serve must show proof over changed work as stale, got %+v", rows)
	}
	if err := closeV7Cmd(Args{"vault": vault, "quiet": "true", "id": "APP-T-0001", "by": "human:sarav", "reason": "accepted from serve"}); err != nil {
		t.Fatalf("close over stale proof must rerun the accepted check, got %v", err)
	}
	if status := stringField(adoptStatus(t, vault, "APP-T-0001"), "status"); status != "done" {
		t.Fatalf("status = %q, want done", status)
	}

	// A check that fails after the rerun still refuses the close.
	vault, store, project = adoptFixture(t, "APP-T-0002", nil)
	if first := adoptRun(t, vault, store, project.ProjectID, "APP-T-0002", "agent:devin"); first.Lane != runLaneReview {
		t.Fatalf("expected review-only adoption, got %+v", first)
	}
	if err := os.Remove(filepath.Join(v7RepoRoot(vault), "submitted.txt")); err != nil {
		t.Fatal(err)
	}
	if err := closeV7Cmd(Args{"vault": vault, "quiet": "true", "id": "APP-T-0002", "by": "human:sarav", "reason": "accepted from serve"}); err == nil {
		t.Fatal("close must refuse when the rerun check fails")
	}
}

func TestAdoptCompletedWorkAuthorization(t *testing.T) {
	slowTest(t)
	t.Run("inert agent stops at review, a person closes", func(t *testing.T) {
		vault, store, project := adoptFixture(t, "APP-T-0001", nil)
		result := adoptRun(t, vault, store, project.ProjectID, "APP-T-0001", "agent:devin")
		if !result.OK || result.Lane != runLaneReview {
			t.Fatalf("expected review-only adoption, got %+v", result)
		}
		if stringField(adoptStatus(t, vault, "APP-T-0001"), "status") != "review" {
			t.Fatal("agent adoption must stop at review")
		}
		if again := adoptRun(t, vault, store, project.ProjectID, "APP-T-0001", "agent:devin"); !again.OK || again.Lane != runLaneReview {
			t.Fatalf("agent replay must stay in review, got %+v", again)
		}
		if closed := adoptRun(t, vault, store, project.ProjectID, "APP-T-0001", "human:sarav"); !closed.OK || closed.Lane != "" {
			t.Fatalf("human adoption must close, got %+v", closed)
		}
		if stringField(adoptStatus(t, vault, "APP-T-0001"), "status") != "done" {
			t.Fatal("human adoption did not close the task")
		}
	})
	t.Run("malformed verification row refuses before checks", func(t *testing.T) {
		vault, store, project := adoptFixture(t, "APP-T-0001", nil)
		rewriteTaskFile(t, vault, "APP-T-0001", func(data map[string]any, body string) (map[string]any, string) {
			return data, replaceSection(body, "## Verification", "| Covers | Check | Result | Notes |\n| --- | --- | --- | --- |\n| A1 | command: grep -E 'a|b' submitted.txt | pending | |\n")
		})
		result := adoptRun(t, vault, store, project.ProjectID, "APP-T-0001", "human:sarav")
		if !result.Refused || !strings.Contains(result.Reason, `\|`) {
			t.Fatalf("expected escaped-pipe refusal, got %+v", result)
		}
	})
	t.Run("human allowed", func(t *testing.T) {
		vault, store, project := adoptFixture(t, "APP-T-0001", nil)
		result := adoptRun(t, vault, store, project.ProjectID, "APP-T-0001", "human:sarav")
		if !result.OK || result.Refused {
			t.Fatalf("expected success, got %+v", result)
		}
	})
	t.Run("wave armed agent allowed", func(t *testing.T) {
		vault, store, project := adoptFixture(t, "APP-T-0001", map[string]any{"wave": "W-0001"})
		writeDirectWave(t, vault, "W-0001", []string{"APP-T-0001"}, map[string]any{"status": "active"})
		idx, err := loadV7Index(vault)
		if err != nil {
			t.Fatal(err)
		}
		wave, err := resolveV7Note(vault, "W-0001", "wave")
		if err != nil {
			t.Fatal(err)
		}
		fingerprint, issues := waveMaterialFingerprint(vault, idx, wave)
		if len(issues) > 0 {
			t.Fatalf("wave material fingerprint issues: %#v", issues)
		}
		rewriteWaveBody(t, vault, "W-0001", func(data map[string]any, body string) (map[string]any, string) {
			data["authorization"] = "armed"
			data["authorization_fingerprint"] = fingerprint
			data["authorized_at"] = time.Now().UTC().Format(time.RFC3339)
			return data, body
		})
		result := adoptRun(t, vault, store, project.ProjectID, "APP-T-0001", "agent:devin")
		if !result.OK || result.Refused {
			t.Fatalf("expected success, got %+v", result)
		}
		if stringField(adoptStatus(t, vault, "APP-T-0001"), "status") != "done" {
			t.Fatalf("status = %q", stringField(adoptStatus(t, vault, "APP-T-0001"), "status"))
		}
	})
}

func TestAdoptCompletedWorkDriftAndUnsafeRefusals(t *testing.T) {
	slowTest(t)
	t.Run("stale state_rev refuses atomically", func(t *testing.T) {
		vault, store, project := adoptFixture(t, "APP-T-0001", nil)
		taskPath := filepath.Join(vault, "work", "tasks", "APP-T-0001.md")
		data, body, err := parseFrontmatterMustRead(taskPath)
		if err != nil {
			t.Fatal(err)
		}
		data["state_rev"] = "sha256:bogus"
		content, err := serializeDocument(data, body, v7FrontmatterOrder["task"])
		if err != nil {
			t.Fatal(err)
		}
		if err := writeText(taskPath, content); err != nil {
			t.Fatal(err)
		}
		result := adoptRun(t, vault, store, project.ProjectID, "APP-T-0001", "human:sarav")
		if !result.Refused {
			t.Fatalf("expected refusal, got %+v", result)
		}
		after := adoptStatus(t, vault, "APP-T-0001")
		if stringField(after, "status") != "ready" || stringField(after, "implementation_source") != "" {
			t.Fatalf("refusal was not atomic: %v", after)
		}
	})
	t.Run("scope escaping repo refuses before checks", func(t *testing.T) {
		vault, store, project := adoptFixture(t, "APP-T-0001", nil)
		rewriteTaskFile(t, vault, "APP-T-0001", func(data map[string]any, body string) (map[string]any, string) {
			data["owned_paths"] = []string{"../escape.txt"}
			return data, body
		})
		result := adoptRun(t, vault, store, project.ProjectID, "APP-T-0001", "human:sarav")
		if !result.Refused {
			t.Fatalf("expected refusal, got %+v", result)
		}
		if stringField(adoptStatus(t, vault, "APP-T-0001"), "status") != "ready" {
			t.Fatal("unsafe scope mutated status")
		}
	})
	t.Run("unreadable scoped material refuses", func(t *testing.T) {
		vault, store, project := adoptFixture(t, "APP-T-0001", map[string]any{
			"owned_paths": []string{"missing/file.go"},
		})
		result := adoptRun(t, vault, store, project.ProjectID, "APP-T-0001", "human:sarav")
		if !result.Refused {
			t.Fatalf("expected refusal, got %+v", result)
		}
		if stringField(adoptStatus(t, vault, "APP-T-0001"), "status") != "ready" {
			t.Fatal("unreadable material mutated status")
		}
	})
}

func TestAdoptCompletedWorkFailedVerificationNoTransition(t *testing.T) {
	slowTest(t)
	vault, store, project := adoptFixture(t, "APP-T-0001", nil)
	rewriteTaskFile(t, vault, "APP-T-0001", func(data map[string]any, body string) (map[string]any, string) {
		rows := parseV7VerificationRows(body)
		rows[0].Check, rows[0].Result, rows[0].Notes = "command: test -f does-not-exist.txt", "pending", ""
		data["proof_status"] = "pending"
		return data, replaceSection(body, "## Verification", renderV7VerificationTable(rows))
	})
	result := adoptRun(t, vault, store, project.ProjectID, "APP-T-0001", "human:sarav")
	if !result.Refused || result.OK || result.Admitted {
		t.Fatalf("expected refusal, got %+v", result)
	}
	data := adoptStatus(t, vault, "APP-T-0001")
	status := stringField(data, "status")
	if status == "review" || status == "done" {
		t.Fatalf("failed verification transitioned to %q", status)
	}
	if stringField(data, "implementation_source") != "" {
		t.Fatal("failed verification wrote adoption marker")
	}
}

func TestAdoptCompletedWorkPostVerificationGateRefusalLeavesNoMarker(t *testing.T) {
	slowTest(t)
	vault, store, project := adoptFixture(t, "APP-T-0001", map[string]any{
		"proof_required": []any{"command", "independent_review"},
	})
	adoptCompletedBeforeCommitHook = func() {
		adoptCompletedBeforeCommitHook = nil
		writeHumanGate(t, vault, "APP-G-0001", "APP-T-0001")
	}
	t.Cleanup(func() { adoptCompletedBeforeCommitHook = nil })

	result, err := adoptCompletedWork(vault, store, project.ProjectID, "APP-T-0001", "human:sarav", 3, time.Now().UTC())
	if err == nil && !result.Refused {
		t.Fatalf("expected post-verification refusal, got result=%+v err=%v", result, err)
	}
	data := adoptStatus(t, vault, "APP-T-0001")
	if stringField(data, "status") == "review" || stringField(data, "implementation_source") != "" {
		t.Fatalf("refused transition left partial adoption state: %v", data)
	}
}

func TestAdoptCompletedWorkPostVerificationDependencyDriftLeavesNoMarker(t *testing.T) {
	slowTest(t)
	vault, store, project := adoptFixture(t, "APP-T-0001", map[string]any{"dependencies": []any{"APP-T-0002:hard"}})
	writeDirectTask(t, vault, "APP-T-0002", "", map[string]any{"status": "done", "readiness": "done"})
	adoptCompletedBeforeCommitHook = func() {
		adoptCompletedBeforeCommitHook = nil
		rewriteTaskFile(t, vault, "APP-T-0002", func(data map[string]any, body string) (map[string]any, string) {
			data["updated_by"] = "human:concurrent"
			return data, body
		})
	}
	t.Cleanup(func() { adoptCompletedBeforeCommitHook = nil })

	if result, err := adoptCompletedWork(vault, store, project.ProjectID, "APP-T-0001", "human:sarav", 3, time.Now().UTC()); err == nil && !result.Refused {
		t.Fatalf("expected dependency drift refusal, got result=%+v err=%v", result, err)
	}
	data := adoptStatus(t, vault, "APP-T-0001")
	if stringField(data, "status") == "done" || stringField(data, "implementation_source") != "" {
		t.Fatalf("dependency drift left partial adoption state: %v", data)
	}
}

func TestAdoptCompletedWorkMaterialMutationAtCommitRollsBack(t *testing.T) {
	slowTest(t)
	vault, store, project := adoptFixture(t, "APP-T-0001", nil)
	adoptCompletedBeforeWriteHook = func() {
		adoptCompletedBeforeWriteHook = nil
		if err := writeText(filepath.Join(v7RepoRoot(vault), "submitted.txt"), "concurrent mutation\n"); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { adoptCompletedBeforeWriteHook = nil })

	if result, err := adoptCompletedWork(vault, store, project.ProjectID, "APP-T-0001", "human:sarav", 3, time.Now().UTC()); err == nil && !result.Refused {
		t.Fatalf("expected material drift refusal, got result=%+v err=%v", result, err)
	}
	data := adoptStatus(t, vault, "APP-T-0001")
	if stringField(data, "status") == "done" || stringField(data, "implementation_source") != "" {
		t.Fatalf("material drift left partial adoption state: %v", data)
	}
}

func TestAdoptCompletedWorkReviewProvenanceFence(t *testing.T) {
	slowTest(t)
	vault, store, project := adoptFixture(t, "APP-T-0001", map[string]any{
		"proof_required": []any{"command", "independent_review"},
	})
	result := adoptRun(t, vault, store, project.ProjectID, "APP-T-0001", "human:sarav")
	if !result.OK {
		t.Fatalf("adoption failed: %+v", result)
	}
	note, err := resolveV7Note(vault, "APP-T-0001", "task")
	if err != nil {
		t.Fatal(err)
	}

	// Unknown reviewer identity (no native conversation, no dispatch
	// attempt): binding must refuse rather than present external/unknown
	// provenance as proven independence.
	if _, err := reviewImplementationBinding(store, RunStatus{}, note, vault); err == nil {
		t.Fatal("unknown reviewer claimed independence on adopted work")
	} else if !strings.Contains(err.Error(), "external/unknown") {
		t.Fatalf("unexpected refusal: %v", err)
	}

	// Known reviewer identity binds truthfully: implementation provenance is
	// recorded as external/unknown and can never equal the reviewer actor.
	t.Setenv("CODEX_SESSION_ID", "conv-reviewer-1")
	binding, err := reviewImplementationBinding(store, RunStatus{}, note, vault)
	if err != nil {
		t.Fatalf("known reviewer binding failed: %v", err)
	}
	if binding.ImplementationActor != "external/unknown" {
		t.Fatalf("ImplementationActor = %q", binding.ImplementationActor)
	}
	if binding.ReviewerActor == "" || binding.ReviewerActor == binding.ImplementationActor {
		t.Fatalf("sentinel collided with reviewer actor: %+v", binding)
	}
	// A dispatched attempt identity qualifies only when durable runtime state
	// binds it to this project, task, and review lane.
	t.Setenv("CODEX_SESSION_ID", "")
	t.Setenv("TUSKER_ATTEMPT_ID", "attempt-reviewer-1")
	run := RunStatus{ProjectID: project.ProjectID, RecordID: "APP-T-0001", ItemID: "APP-T-0001", Lane: runLaneReview, LeaseState: string(LeaseStateClaimed), LeaseOwner: "reviewer:agent", LeaseGeneration: 1, LeaseExpiresAt: time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano), ActiveAttemptID: "attempt-reviewer-1"}
	if err := store.UpsertRun(run); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveAttempt(RunAttempt{AttemptID: "attempt-reviewer-1", ProjectID: project.ProjectID, RecordID: "APP-T-0001", ItemID: "APP-T-0001", Lane: runLaneReview}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveRunAuthorization(RunAuthorization{ProjectID: project.ProjectID, RecordID: "APP-T-0001", LeaseGeneration: 1, AttemptID: "attempt-reviewer-1", Source: "tusker_cli", Actor: "reviewer:agent"}); err != nil {
		t.Fatal(err)
	}
	if _, err := reviewImplementationBinding(store, run, note, vault); err != nil {
		t.Fatalf("dispatched reviewer binding failed: %v", err)
	}
	stale := run
	stale.ActiveAttemptID = "attempt-superseded"
	if _, err := reviewImplementationBinding(store, stale, note, vault); err == nil {
		t.Fatal("superseded ActiveAttemptID claimed adopted review")
	}
	released := run
	released.LeaseState = string(LeaseStateReleased)
	if _, err := reviewImplementationBinding(store, released, note, vault); err == nil {
		t.Fatal("released review lease claimed adopted review")
	}
	unauthorized := run
	unauthorized.ActiveAttemptID, unauthorized.LeaseGeneration = "attempt-no-auth", 2
	if err := store.UpsertRun(unauthorized); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveAttempt(RunAttempt{AttemptID: "attempt-no-auth", ProjectID: project.ProjectID, RecordID: "APP-T-0001", ItemID: "APP-T-0001", Lane: runLaneReview}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TUSKER_ATTEMPT_ID", "attempt-no-auth")
	if _, err := reviewImplementationBinding(store, unauthorized, note, vault); err == nil {
		t.Fatal("review attempt without current authorization claimed adopted review")
	}
	if err := store.UpsertRun(run); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, projectID, recordID, lane string
	}{
		{"wrong project", "other-project", "APP-T-0001", runLaneReview},
		{"wrong task", project.ProjectID, "APP-T-9999", runLaneReview},
		{"wrong lane", project.ProjectID, "APP-T-0001", runLaneExecute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attemptID := "attempt-" + strings.ReplaceAll(tc.name, " ", "-")
			if err := store.SaveAttempt(RunAttempt{AttemptID: attemptID, ProjectID: tc.projectID, RecordID: tc.recordID, ItemID: tc.recordID, Lane: tc.lane}); err != nil {
				t.Fatal(err)
			}
			t.Setenv("TUSKER_ATTEMPT_ID", attemptID)
			if _, err := reviewImplementationBinding(store, run, note, vault); err == nil {
				t.Fatal("unbound dispatched attempt claimed adopted review")
			}
		})
	}
}

// adoptOwnershipHolder plants a holder task and its run row the way ownership
// arriving during verification would appear: after the early admission checks
// have passed, so only the final commit fence can refuse it.
func adoptOwnershipHolder(t *testing.T, vault string, store *RuntimeStore, projectID, holderID string, holderPaths []string, mutate func(*RunStatus)) {
	t.Helper()
	writeDirectTask(t, vault, holderID, "", map[string]any{
		"status": "ready", "readiness": "ready", "owned_paths": holderPaths,
	})
	now := time.Now().UTC()
	run := RunStatus{
		ProjectID: projectID, RecordID: holderID, ItemID: holderID,
		LeaseState: string(LeaseStateClaimed), LeaseOwner: "owner:agent",
		LeaseGeneration: 1,
		LeaseExpiresAt:  now.Add(time.Hour).Format(time.RFC3339),
		StartedAt:       now.Add(-time.Minute).Format(time.RFC3339),
		UpdatedAt:       now.Format(time.RFC3339),
	}
	if mutate != nil {
		mutate(&run)
	}
	if err := store.UpsertRun(run); err != nil {
		t.Fatal(err)
	}
}

func adoptOwnershipArrivingDuringVerification(t *testing.T, vault string, store *RuntimeStore, projectID, holderID string, holderPaths []string, mutate func(*RunStatus)) {
	t.Helper()
	adoptCompletedBeforeCommitHook = func() {
		adoptCompletedBeforeCommitHook = nil
		adoptOwnershipHolder(t, vault, store, projectID, holderID, holderPaths, mutate)
	}
	t.Cleanup(func() { adoptCompletedBeforeCommitHook = nil })
}

func adoptRefusedClean(t *testing.T, vault, status string, result serveRecoveryResult, err error) {
	t.Helper()
	if err == nil && !result.Refused {
		t.Fatalf("expected ownership refusal, got result=%+v err=%v", result, err)
	}
	if result.Admitted {
		t.Fatalf("refused adoption was admitted: %+v", result)
	}
	data := adoptStatus(t, vault, "APP-T-0001")
	if got := stringField(data, "status"); got == "done" || got == "review" {
		t.Fatalf("refused adoption published %q", got)
	}
	if stringField(data, "implementation_source") != "" || stringField(data, "adopted_at") != "" {
		t.Fatalf("refused adoption left a marker: %v", data)
	}
	if status != "" {
		if got := stringField(data, "status"); got != status {
			t.Fatalf("status = %q, want %q", got, status)
		}
	}
}

func TestExternalReviewAdoptionOwnership(t *testing.T) {
	slowTest(t)
	t.Run("overlapping owner arriving during verification refuses", func(t *testing.T) {
		vault, store, project := adoptFixture(t, "APP-T-0001", nil)
		adoptOwnershipArrivingDuringVerification(t, vault, store, project.ProjectID, "APP-T-0002", []string{"submitted.txt"}, nil)
		result, err := adoptCompletedWork(vault, store, project.ProjectID, "APP-T-0001", "human:sarav", 3, time.Now().UTC())
		adoptRefusedClean(t, vault, "ready", result, err)
		if err == nil && !strings.Contains(result.Reason, "APP-T-0002") {
			t.Fatalf("refusal does not identify the holder: %q", result.Reason)
		}
	})
	t.Run("claimed but not spawned overlapping holder blocks", func(t *testing.T) {
		vault, store, project := adoptFixture(t, "APP-T-0001", nil)
		adoptOwnershipArrivingDuringVerification(t, vault, store, project.ProjectID, "APP-T-0002", []string{"submitted.txt"}, func(run *RunStatus) {
			run.ProcessPID, run.ProcessPGID, run.ProcessStartedAt = 0, 0, ""
		})
		result, err := adoptCompletedWork(vault, store, project.ProjectID, "APP-T-0001", "human:sarav", 3, time.Now().UTC())
		adoptRefusedClean(t, vault, "ready", result, err)
	})
	t.Run("same task claimed holder blocks", func(t *testing.T) {
		vault, store, project := adoptFixture(t, "APP-T-0001", nil)
		adoptOwnershipArrivingDuringVerification(t, vault, store, project.ProjectID, "APP-T-0001", []string{"submitted.txt"}, nil)
		result, err := adoptCompletedWork(vault, store, project.ProjectID, "APP-T-0001", "human:sarav", 3, time.Now().UTC())
		adoptRefusedClean(t, vault, "ready", result, err)
	})
	t.Run("live overlapping holder with expired lease blocks", func(t *testing.T) {
		if _, ok := processStartTime(os.Getpid()); !ok {
			t.Skip("platform does not expose a verifiable process start time")
		}
		vault, store, project := adoptFixture(t, "APP-T-0001", nil)
		adoptOwnershipArrivingDuringVerification(t, vault, store, project.ProjectID, "APP-T-0002", []string{"submitted.txt"}, func(run *RunStatus) {
			now := time.Now().UTC()
			run.LeaseExpiresAt = now.Add(-time.Minute).Format(time.RFC3339)
			run.ProcessPID = os.Getpid()
			run.ProcessStartedAt = recordedProcessStartTime(os.Getpid(), "")
		})
		result, err := adoptCompletedWork(vault, store, project.ProjectID, "APP-T-0001", "human:sarav", 3, time.Now().UTC())
		adoptRefusedClean(t, vault, "ready", result, err)
		if err == nil && !strings.Contains(result.Reason, "lease_expired_process_alive") {
			t.Fatalf("refusal omits the liveness verdict: %q", result.Reason)
		}
	})
	t.Run("disjoint holder does not block", func(t *testing.T) {
		vault, store, project := adoptFixture(t, "APP-T-0001", nil)
		adoptOwnershipArrivingDuringVerification(t, vault, store, project.ProjectID, "APP-T-0002", []string{"unrelated/other.txt"}, nil)
		result := adoptRun(t, vault, store, project.ProjectID, "APP-T-0001", "human:sarav")
		if !result.OK || result.Refused {
			t.Fatalf("disjoint holder blocked adoption: %+v", result)
		}
		if stringField(adoptStatus(t, vault, "APP-T-0001"), "status") != "done" {
			t.Fatalf("status = %q, want done", stringField(adoptStatus(t, vault, "APP-T-0001"), "status"))
		}
	})
	t.Run("no owner adoption completes and review queues", func(t *testing.T) {
		vault, store, project := adoptFixture(t, "APP-T-0001", nil)
		if result := adoptRun(t, vault, store, project.ProjectID, "APP-T-0001", "human:sarav"); !result.OK || !result.Admitted {
			t.Fatalf("no-owner adoption failed: %+v", result)
		}
		reviewVault, reviewStore, reviewProject := adoptFixture(t, "APP-T-0001", map[string]any{
			"proof_required": []any{"command", "independent_review"},
		})
		review := adoptRun(t, reviewVault, reviewStore, reviewProject.ProjectID, "APP-T-0001", "human:sarav")
		if !review.OK || review.Lane != runLaneReview {
			t.Fatalf("no-owner review adoption failed: %+v", review)
		}
	})
	t.Run("refusal releases the exclusion and fences stay intact", func(t *testing.T) {
		vault, store, project := adoptFixture(t, "APP-T-0001", nil)
		adoptOwnershipArrivingDuringVerification(t, vault, store, project.ProjectID, "APP-T-0002", []string{"submitted.txt"}, nil)
		first, err := adoptCompletedWork(vault, store, project.ProjectID, "APP-T-0001", "human:sarav", 3, time.Now().UTC())
		adoptRefusedClean(t, vault, "ready", first, err)
		// The hook self-clears and the holder releases, so the retry proves
		// both lock interleavings terminate instead of deadlocking behind
		// the refused attempt.
		now := time.Now().UTC()
		if err := store.UpsertRun(RunStatus{
			ProjectID: project.ProjectID, RecordID: "APP-T-0002", ItemID: "APP-T-0002",
			LeaseState: string(LeaseStateReleased), LeaseOwner: "owner:agent",
			LeaseExpiresAt: now.Add(time.Hour).Format(time.RFC3339),
			UpdatedAt:      now.Format(time.RFC3339),
		}); err != nil {
			t.Fatal(err)
		}
		if second := adoptRun(t, vault, store, project.ProjectID, "APP-T-0001", "human:sarav"); !second.OK || !second.Admitted {
			t.Fatalf("retry after refusal failed: %+v", second)
		}
		failingVault, failingStore, failingProject := adoptFixture(t, "APP-T-0001", nil)
		rewriteTaskFile(t, failingVault, "APP-T-0001", func(data map[string]any, body string) (map[string]any, string) {
			rows := parseV7VerificationRows(body)
			rows[0].Check, rows[0].Result, rows[0].Notes = "command: test -f does-not-exist.txt", "pending", ""
			data["proof_status"] = "pending"
			return data, replaceSection(body, "## Verification", renderV7VerificationTable(rows))
		})
		failing, failingErr := adoptCompletedWork(failingVault, failingStore, failingProject.ProjectID, "APP-T-0001", "human:sarav", 3, time.Now().UTC())
		if failingErr == nil && (!failing.Refused || failing.OK) {
			t.Fatalf("failing verification was adopted: %+v", failing)
		}
	})
}

func TestAdoptCompletedWorkClaimedLifecycleUnchanged(t *testing.T) {
	slowTest(t)
	// A task in review that was NOT adopted still requires the strict
	// implementation-revision fence; nothing about rerun_checks/review
	// loosened for the ordinary claimed lifecycle.
	vault, store, project := adoptFixture(t, "APP-T-0001", nil)
	rewriteTaskFile(t, vault, "APP-T-0001", func(data map[string]any, body string) (map[string]any, string) {
		data["status"] = "review"
		data["work_revision"] = 0
		data["source_sha"] = ""
		return data, body
	})
	note, err := resolveV7Note(vault, "APP-T-0001", "task")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reviewImplementationBinding(store, RunStatus{}, note, vault); err == nil {
		t.Fatal("unadopted review task bound without implementation provenance")
	}
	result := adoptRun(t, vault, store, project.ProjectID, "APP-T-0001", "human:sarav")
	if !result.Refused {
		t.Fatalf("expected refusal on foreign review task, got %+v", result)
	}
}

func TestAdoptOwnedPathsTouched(t *testing.T) {
	files := []string{"crates/a/src/cdc.rs", "Cargo.toml"}
	for _, owned := range [][]string{{"crates/a/src/cdc.rs"}, {"crates/a"}, {"crates/a/"}, {"./Cargo.toml"}, {"crates/*/src/cdc.rs"}} {
		if !adoptOwnedPathsTouched(owned, files) {
			t.Fatalf("%v should match %v", owned, files)
		}
	}
	for _, owned := range [][]string{{"crates/ab"}, {"crates/b"}, {}} {
		if adoptOwnedPathsTouched(owned, files) {
			t.Fatalf("%v should not match %v", owned, files)
		}
	}
}
