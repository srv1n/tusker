package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The read and projection surfaces must agree with the task records: a
// dependency wait disappears with the dependency, a done task is delivered,
// and prose is never mistaken for a raw log.

func TestRecordAgreementProjectionClearsStaleDependencyNextAction(t *testing.T) {
	dep := Note{Data: map[string]any{"schema": "tusker.task/v7", "kind": "task", "id": "APP-T-0014", "status": "done"}}
	idx := v7Index{Tasks: map[string]Note{"APP-T-0014": dep}}
	cases := []struct {
		name, source, action, want string
	}{
		{"source rewritten but text kept", "task", "Wait for dependency APP-T-0014 to reach done.", v7DefaultReadyNextAction},
		{"dependency source", "dependency", "Wait for dependency APP-T-0014 to reach done.", v7DefaultReadyNextAction},
		{"gate source", "gate", "Approve the release.", v7DefaultReadyNextAction},
		{"authored action survives", "task", "Rebase on the new schema first.", "Rebase on the new schema first."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			task := Note{Data: map[string]any{
				"schema": "tusker.task/v7", "kind": "task", "id": "APP-T-0013", "status": "ready",
				"dependencies": []any{"APP-T-0014"}, "next_source": tc.source, "next_action": tc.action,
			}}
			idx.Tasks["APP-T-0013"] = task
			got := v7ProjectedTaskState("", task, idx)
			if stringField(got, "readiness") != "ready" || stringField(got, "next_action") != tc.want {
				t.Fatalf("projection = %#v, want ready with next_action %q", got, tc.want)
			}
		})
	}
}

func TestRecordAgreementCapsuleDerivesNextActionFromLiveDependencies(t *testing.T) {
	dep := Note{Data: map[string]any{"schema": "tusker.task/v7", "kind": "task", "id": "APP-T-0010", "status": "done"}}
	task := Note{Data: map[string]any{
		"schema": "tusker.task/v7", "kind": "task", "id": "APP-T-0012", "title": "Dependent", "status": "ready",
		"readiness": "blocked_by_dependency", "next_source": "dependency", "next_ref": "APP-T-0010",
		"next_action": "Wait for dependency APP-T-0010 to reach done.",
	}}
	idx := v7Index{Tasks: map[string]Note{"APP-T-0010": dep, "APP-T-0012": task}}
	capsule := renderCapsuleWithIndex(task, "", idx)
	if strings.Contains(capsule, "Wait for dependency") || !strings.Contains(capsule, "- Next action: "+v7DefaultReadyNextAction) {
		t.Fatalf("capsule repeated a stale dependency wait:\n%s", capsule)
	}
}

func TestRecordAgreementEditClearingDependenciesRecomputesNextAction(t *testing.T) {
	vault := v7DirectTestVault(t)
	t.Setenv("TUSKER_STATE_ROOT", filepath.Join(t.TempDir(), "state"))
	writeDirectTask(t, vault, "APP-T-0010", "", map[string]any{"status": "ready", "readiness": "ready"})
	writeDirectTask(t, vault, "APP-T-0012", "", map[string]any{
		"status": "ready", "readiness": "blocked_by_dependency", "dependencies": []any{"APP-T-0010"},
		"next_owner": "blocked_dependency", "next_source": "dependency", "next_ref": "APP-T-0010",
		"next_action": "Wait for dependency APP-T-0010 to reach done.",
	})
	captureStdout(t, func() {
		if err := editCmd(Args{"vault": vault, "_pos0": "APP-T-0012", "dependencies": "", "by": "agent:test", "quiet": "true"}); err != nil {
			t.Fatal(err)
		}
	})
	note := walkthroughNote(t, vault, "APP-T-0012")
	if len(normalizeList(note.Data["dependencies"])) != 0 {
		t.Fatalf("dependencies not cleared: %#v", note.Data["dependencies"])
	}
	if got := stringField(note.Data, "next_action"); strings.Contains(got, "Wait for dependency") || stringField(note.Data, "readiness") != "ready" {
		t.Fatalf("dependency edit left a stale wait: readiness=%q next_action=%q", stringField(note.Data, "readiness"), got)
	}
}

func TestRecordAgreementWaveTreatsDoneAsDeliveredWithoutReceipts(t *testing.T) {
	vault, store, project := authorityFixture(t)
	// writePendingDirectTask leaves no authenticated receipt behind the pass
	// row the thin done path writes; done must still be delivered.
	for _, id := range []string{"APP-T-0001", "APP-T-0002"} {
		writePendingDirectTask(t, vault, id, "W-0001", nil)
	}
	rewriteTaskFile(t, vault, "APP-T-0001", func(data map[string]any, body string) (map[string]any, string) {
		rows := parseV7VerificationRows(body)
		rows[0].Result, rows[0].Notes = "pass", "reported by agent:test at deadbeef"
		data["status"], data["readiness"], data["closed_commit"] = "done", "done", "deadbeef"
		return data, replaceSection(body, "## Verification", renderV7VerificationTable(rows))
	})
	rewriteTaskFile(t, vault, "APP-T-0002", func(data map[string]any, body string) (map[string]any, string) {
		data["status"], data["readiness"] = "review", "waiting_on_review"
		return data, body
	})
	writeDirectWave(t, vault, "W-0001", []string{"APP-T-0001", "APP-T-0002"}, nil)

	review, err := buildDirectWaveReview(vault, store, project.ProjectID, "W-0001", nil)
	if err != nil {
		t.Fatal(err)
	}
	if done := walkthroughMember(t, review, "APP-T-0001"); done.Phase != "completed" || done.ProofInvalidation != nil {
		t.Fatalf("done member not delivered: %#v", done)
	}
	if awaiting := walkthroughMember(t, review, "APP-T-0002"); awaiting.Phase != "awaiting_review" {
		t.Fatalf("review member not awaiting review: %#v", awaiting)
	}
	for _, blocker := range review.Blockers {
		if strings.HasPrefix(blocker.Code, "STRICT_PROOF_") {
			t.Fatalf("wave review demanded legacy receipts: %#v", blocker)
		}
	}

	idx, err := loadV7Index(vault)
	if err != nil {
		t.Fatal(err)
	}
	wave := idx.Waves["W-0001"]
	brief := buildWaveBriefWithRuns(idx, wave, nil)
	if brief.Outcome.Counts["delivered"] != 1 || !strings.HasPrefix(brief.Outcome.Summary, "Delivered 1 of 2") {
		t.Fatalf("brief miscounted delivered work: %#v %q", brief.Outcome.Counts, brief.Outcome.Summary)
	}
	if state := brief.Outcome.Tasks[0]; state.Proof != "satisfied" || state.Landing != "landed" {
		t.Fatalf("done task brief state = %#v", state)
	}
	states := map[string]string{}
	for _, member := range buildArmedWaveSnapshot(vault, idx, wave, nil, time.Now().UTC()).Members {
		states[member.ID] = member.State
	}
	if states["APP-T-0001"] != armedWaveDone || states["APP-T-0002"] != armedWaveReview {
		t.Fatalf("wave snapshot states = %#v", states)
	}
	if line := v7WaveProofLine(vault, idx, idx.Tasks["APP-T-0001"]); line != "delivered" {
		t.Fatalf("done proof line = %q", line)
	}
	if line := v7WaveProofLine(vault, idx, idx.Tasks["APP-T-0002"]); line != "awaiting review" {
		t.Fatalf("review proof line = %q", line)
	}
}

func TestRecordAgreementRawLogDetectionUsesLineStructure(t *testing.T) {
	prose := []string{
		"We decided the gate should pass when the owner signs off and fail otherwise.",
		"PASS and FAIL counts in the old dashboard disagreed with the ledger.",
		"If a check fails, the task returns to rework; a pass moves it forward.",
		"Pass rates were measured across three waves; the fail rate fell.",
		"A failing review should not block a passing build.",
		"- Proposal: report pass/fail per row instead of per task.",
		"See cmd/tusker/v7_validation.go:1679 for the old pass/fail heuristic.",
	}
	for _, line := range prose {
		if v7RawLogLine(line) {
			t.Errorf("prose line flagged as raw log: %q", line)
		}
	}
	logs := []string{
		"--- FAIL: TestOne (0.00s)",
		"=== RUN   TestOne",
		"ok  \ttusker/cmd/tusker\t1.234s",
		"FAIL\ttusker/cmd/tusker\t0.5s",
		"FAIL",
		"2026-11-28T10:00:00Z INFO starting daemon",
		"2026/11/28 10:00:00 listening on :8080",
		"panic: runtime error: index out of range",
		"goroutine 1 [running]:",
		"\t/Users/x/tusker/cmd/tusker/main.go:42 +0x1d",
		"    at Object.<anonymous> (/app/index.js:10:5)",
		"  File \"app.py\", line 3, in <module>",
		"./main.go:12:3: undefined: foo",
		"exit status 1",
	}
	for _, line := range logs {
		if !v7RawLogLine(line) {
			t.Errorf("raw log line not detected: %q", line)
		}
	}

	vault := filepath.Join(t.TempDir(), "tusker")
	if err := bootstrap(Args{"vault": vault, "quiet": "true"}); err != nil {
		t.Fatal(err)
	}
	validate := func(body string) []Issue {
		note := Note{Data: map[string]any{
			"schema": "tusker.task/v7", "kind": "task", "id": "APP-T-0001", "project": "tusker", "title": "Raw log",
			"epic": "APP", "status": "ready", "readiness": "ready", "priority": "p2", "risk": "low",
			"next_owner": "agent", "next_action": "Execute the task contract.",
		}, Body: body, RelativePath: "work/tasks/APP-T-0001.md"}
		errs, _ := validateV7Note(note, validationContext{VaultPath: vault, RelativePath: note.RelativePath}, note.RelativePath)
		return errs
	}
	if errs := validate("## Intent\n\n" + strings.Join(prose, "\n") + "\n"); issuesContainCode(errs, "TASK_RAW_LOG_IN_BODY") {
		t.Fatalf("decision prose flagged as raw log: %#v", errs)
	}
	if errs := validate("## Intent\n\nDebug output:\n\n" + strings.Join(logs, "\n") + "\n"); !issuesContainCode(errs, "TASK_RAW_LOG_IN_BODY") {
		t.Fatalf("pasted test output not flagged: %#v", errs)
	}
	run := "## Intent\n\nFAIL test one\nFAIL test two\nFAIL test three\nFAIL test four\nFAIL test five\n"
	if errs := validate(run); !issuesContainCode(errs, "TASK_RAW_LOG_IN_BODY") {
		t.Fatalf("run of verdict-prefixed lines not flagged: %#v", errs)
	}
}
