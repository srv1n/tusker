package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSoftwareFactoryProofProductionExecutorRejectsZeroMatch(t *testing.T) {
	vault, id := acceptTestVaultWithTask(t)
	repo := v7RepoRoot(vault)
	if err := writeText(filepath.Join(repo, "go.mod"), "module fixture\n\ngo 1.22\n"); err != nil {
		t.Fatal(err)
	}
	if err := writeText(filepath.Join(repo, "proof_test.go"), "package fixture\nimport \"testing\"\nfunc TestExists(t *testing.T) {}\n"); err != nil {
		t.Fatal(err)
	}
	acceptPendingCommand(t, vault, id, "printf '=== RUN TestExists\\n'; go test ./... -run '^DefinitelyNoSuchTest$' -count=1 -v")
	task, err := resolveV7Note(vault, id, "task")
	if err != nil {
		t.Fatal(err)
	}
	_, _, failures, err := executeV7CommandVerificationRows(vault, task, nil, "reviewer:gate", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(failures) != 1 || !strings.Contains(failures[0].Message, "unsupported selector runner or shell syntax") {
		t.Fatalf("compound zero-match command retained PASS: %#v", failures)
	}
	rows := parseV7VerificationRows(mustBody(t, filepath.Join(vault, "work", "tasks", id+".md")))
	if len(rows) != 1 || rows[0].Result != "fail" || !strings.Contains(rows[0].Notes, "match_count=0") {
		t.Fatalf("zero-match receipt was not retained as failure: %#v", rows)
	}
}

func softwareFactoryFinding(material string, kind string) string {
	return softwareFactoryFindingWithScope(material, kind, "")
}

func softwareFactoryFindingWithScope(material, kind, repairScope string) string {
	scope := ""
	if repairScope != "" {
		scope = `,"repair_scope":"` + repairScope + `"`
	}
	return `{"schema":"` + reviewerFindingSchema + `","id":"F-001","kind":"` + kind + `","acceptance":["A1"],"evidence":["receipt-1"],"consequence":"acceptance is unproven","closure_condition":"re-run the exact proof and attach its receipt"` + scope + `,"material_fingerprint":"` + material + `"}`
}

func softwareFactoryReviewResult(finding string, material string) ReviewResult {
	result := ReviewResult{
		Schema:              reviewResultSchema,
		ProjectID:           "project",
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
		MaterialFingerprint: material,
		Verdict:             "changes_requested",
		Summary:             "actionable finding",
		Findings:            []string{finding},
		EvidenceRefs:        []string{},
		CreatedAt:           "2026-09-14T00:00:00Z",
	}
	result.ResultRevision = reviewResultFingerprint(result)
	return result
}

func TestSoftwareFactoryProofRejectsUnresolvedReviewFindings(t *testing.T) {
	material := "sha256:" + strings.Repeat("b", 64)
	valid := softwareFactoryReviewResult(softwareFactoryFinding(material, "blocking"), material)
	if err := validatePersistedReviewResult(valid); err != nil {
		t.Fatalf("valid structured blocking finding rejected: %v", err)
	}
	for name, mutate := range map[string]func(*ReviewResult){
		"freeform": func(result *ReviewResult) {
			result.Findings = []string{"fix acceptance"}
		},
		"advisory only": func(result *ReviewResult) {
			result.Findings = []string{softwareFactoryFinding(material, "advisory")}
		},
		"stale material": func(result *ReviewResult) {
			result.Findings = []string{softwareFactoryFinding("sha256:"+strings.Repeat("c", 64), "blocking")}
		},
		"duplicate id": func(result *ReviewResult) {
			result.Findings = []string{softwareFactoryFinding(material, "blocking"), softwareFactoryFinding(material, "advisory")}
		},
		"invalid repair scope": func(result *ReviewResult) {
			result.Findings = []string{softwareFactoryFindingWithScope(material, "blocking", "ledger")}
		},
	} {
		t.Run(name, func(t *testing.T) {
			candidate := valid
			mutate(&candidate)
			candidate.ResultRevision = reviewResultFingerprint(candidate)
			if err := validatePersistedReviewResult(candidate); err == nil {
				t.Fatal("unresolved reviewer finding retained completion authority")
			}
		})
	}
}

func TestSoftwareFactoryProofDurableMaterialFindingClosureRequiresNewMaterialAndAttempt(t *testing.T) {
	store, err := OpenRuntimeStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	oldMaterial := "sha256:" + strings.Repeat("1", 64)
	newMaterial := "sha256:" + strings.Repeat("2", 64)
	finding := softwareFactoryFinding(oldMaterial, "blocking")
	prior := softwareFactoryReviewResult(finding, oldMaterial)
	prior.CreatedAt = "2026-09-14T00:00:00Z"
	if _, err := store.SaveReviewResult(prior); err != nil {
		t.Fatal(err)
	}
	candidate := prior
	candidate.AttemptID = "review-2"
	candidate.MaterialFingerprint = newMaterial
	candidate.Verdict = "pass"
	candidate.Findings = nil
	candidate.Summary = "repair independently verified"
	// Reviewer timestamps can collide at second resolution. Durable attempt
	// chronology, not CreatedAt alone, must still retain the prior finding.
	candidate.CreatedAt = prior.CreatedAt
	for _, attempt := range []RunAttempt{
		{AttemptID: prior.AttemptID, ProjectID: "project", RecordID: prior.TaskID, Lane: runLaneReview, WorkRevision: prior.WorkRevision, StartedAt: "2026-09-14T00:00:00Z"},
		{AttemptID: candidate.AttemptID, ProjectID: "project", RecordID: candidate.TaskID, Lane: runLaneReview, WorkRevision: candidate.WorkRevision, StartedAt: "2026-09-14T01:00:00Z"},
	} {
		if err := store.SaveAttempt(attempt); err != nil {
			t.Fatal(err)
		}
	}
	candidate.ResultRevision = reviewResultFingerprint(candidate)
	daemon := &Daemon{store: store}
	if err := daemon.validateReviewFindingClosure("project", candidate); err == nil {
		t.Fatal("pass without an explicit durable closure attestation was accepted")
	}
	sameMaterial := candidate
	sameMaterial.ClosedFindings = []reviewerFindingClosure{{
		Schema: reviewerFindingClosureSchema, ID: "F-001", ClosureCondition: "re-run the exact proof and attach its receipt",
		Evidence: []string{"receipt-2"}, MaterialFingerprint: oldMaterial,
	}}
	sameMaterial.MaterialFingerprint = oldMaterial
	sameMaterial.ResultRevision = reviewResultFingerprint(sameMaterial)
	if err := daemon.validateReviewFindingClosure("project", sameMaterial); err == nil {
		t.Fatal("material finding was closed without changing implementation material")
	}
	closure := reviewerFindingClosure{
		Schema: reviewerFindingClosureSchema, ID: "F-001", ClosureCondition: "re-run the exact proof and attach its receipt",
		Evidence: []string{"receipt-2"}, MaterialFingerprint: newMaterial,
	}
	candidate.ClosedFindings = []reviewerFindingClosure{closure}
	candidate.ResultRevision = reviewResultFingerprint(candidate)
	if _, err := store.SaveReviewResult(candidate); err != nil {
		t.Fatal(err)
	}
	if err := daemon.validateReviewFindingClosure("project", candidate); err != nil {
		t.Fatalf("valid independent closure was rejected: %v", err)
	}
	candidate.AttemptID = prior.AttemptID
	candidate.ResultRevision = reviewResultFingerprint(candidate)
	if err := daemon.validateReviewFindingClosure("project", candidate); err == nil {
		t.Fatal("same review attempt was allowed to close its own finding")
	}
}

func TestSoftwareFactoryProofDurableProofFindingClosureAllowsSameMaterial(t *testing.T) {
	store, err := OpenRuntimeStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	material := "sha256:" + strings.Repeat("3", 64)
	prior := softwareFactoryReviewResult(softwareFactoryFindingWithScope(material, "blocking", reviewerFindingRepairScopeProof), material)
	if _, err := store.SaveReviewResult(prior); err != nil {
		t.Fatal(err)
	}
	candidate := prior
	candidate.AttemptID = "review-proof-2"
	candidate.Verdict = "pass"
	candidate.Findings = nil
	candidate.Summary = "proof independently verified"
	candidate.ClosedFindings = []reviewerFindingClosure{{
		Schema: reviewerFindingClosureSchema, ID: "F-001", ClosureCondition: "re-run the exact proof and attach its receipt",
		Evidence: []string{"receipt-proof-2"}, MaterialFingerprint: material,
	}}
	for _, attempt := range []RunAttempt{
		{AttemptID: prior.AttemptID, ProjectID: "project", RecordID: prior.TaskID, Lane: runLaneReview, WorkRevision: prior.WorkRevision, StartedAt: "2026-09-14T00:00:00Z"},
		{AttemptID: candidate.AttemptID, ProjectID: "project", RecordID: candidate.TaskID, Lane: runLaneReview, WorkRevision: candidate.WorkRevision, StartedAt: "2026-09-14T01:00:00Z"},
	} {
		if err := store.SaveAttempt(attempt); err != nil {
			t.Fatal(err)
		}
	}
	candidate.ResultRevision = reviewResultFingerprint(candidate)
	if err := (&Daemon{store: store}).validateReviewFindingClosure("project", candidate); err != nil {
		t.Fatalf("proof-only finding should close on unchanged exact material: %v", err)
	}

	stale := candidate
	stale.ClosedFindings = []reviewerFindingClosure{{
		Schema: reviewerFindingClosureSchema, ID: "F-001", ClosureCondition: "re-run the exact proof and attach its receipt",
		Evidence: []string{"stale-receipt"}, MaterialFingerprint: "sha256:" + strings.Repeat("4", 64),
	}}
	stale.ResultRevision = reviewResultFingerprint(stale)
	if err := (&Daemon{store: store}).validateReviewFindingClosure("project", stale); err == nil {
		t.Fatal("closure bound to stale material was accepted")
	}
}
