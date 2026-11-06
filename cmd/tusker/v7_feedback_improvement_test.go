package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func feedbackImprovementFixture() feedbackImprovement {
	return feedbackImprovement{GroupKey: "slow-check", Topic: "Repeated unchanged checks", Problem: "An unchanged input triggers the same costly check", Examples: []string{"A task repeated the same suite twice"}, Uncertainties: "The repeat may have been deliberate", ExpectedImpact: "Less repeated work", SmallestChange: "Reuse a current matching check receipt", Scope: "Matching task inputs only", QualityGuardrail: "Changed inputs must rerun checks", MeasurementPlan: "Compare repeated checks and failure escapes on fresh tasks", SingleIssueReason: "One measured high-cost repetition warrants review", Sources: []feedbackImprovementSource{{Kind: "note", Ref: "feedback/agents/deleted.md"}, {Kind: "signal", Ref: "signals/report.json#unchanged"}, {Kind: "evaluation", Ref: "eval/report.json#review"}}}
}
func TestFeedbackImprovementIdentityAndRevision(t *testing.T) {
	repo := t.TempDir()
	vault := filepath.Join(repo, ".tusker")
	p, err := writeFeedbackImprovement(vault, repo, "", feedbackImprovementFixture(), "agent:test")
	if err != nil {
		t.Fatal(err)
	}
	if p.Review.Decision != "pending" || p.Application != nil || p.Measurement.Outcome != "not_measured" {
		t.Fatalf("unexpected inferred state: %+v", p)
	}
	if _, err := writeFeedbackImprovement(vault, repo, "", feedbackImprovementFixture(), "agent:test"); err == nil {
		t.Fatal("duplicate import accepted")
	}
	p.Topic = "Renamed topic"
	p.Review = feedbackImprovementReview{Decision: "accepted", Actor: "human:owner", Time: time.Now().UTC().Format(time.RFC3339Nano), Reason: "Specific bounded fix"}
	updated, err := writeFeedbackImprovement(vault, repo, p.ID, p, "human:owner")
	if err != nil {
		t.Fatal(err)
	}
	if updated.ID != p.ID || updated.Revision == p.Revision || updated.Application != nil || updated.Measurement.Outcome != "not_measured" {
		t.Fatalf("rename or acceptance changed independent state: %+v", updated)
	}
	if _, err := writeFeedbackImprovement(vault, repo, p.ID, p, "human:owner"); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("stale update=%v", err)
	}
	other := t.TempDir()
	q, err := writeFeedbackImprovement(filepath.Join(other, ".tusker"), other, "", feedbackImprovementFixture(), "agent:test")
	if err != nil {
		t.Fatal(err)
	}
	if q.ID == p.ID {
		t.Fatal("same key in another project shares proposal identity")
	}
	if _, err := writeFeedbackImprovement(vault, other, p.ID, updated, "human:owner"); err == nil {
		t.Fatal("cross-project edit accepted")
	}
	items, err := listFeedbackImprovements(vault, repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || !items[0].Sources[0].Missing || items[0].Sources[0].Ref != "feedback/agents/deleted.md" {
		t.Fatalf("missing source lost: %+v", items)
	}
	records, err := feedbackRecordsForVault(vault, repo, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 0 {
		t.Fatal("proposal counted as new source recurrence")
	}
}
func TestFeedbackImprovementEvidenceAndOutcomes(t *testing.T) {
	p := feedbackImprovementFixture()
	p.Review.Decision = "pending"
	p.Measurement.Outcome = "not_measured"
	p.Application = &feedbackImprovementApplication{Reference: "commit:abc"}
	if err := validateFeedbackImprovement(p); err == nil {
		t.Fatal("application without provenance accepted")
	}
	p.Application = nil
	for _, outcome := range []string{"improved", "regressed", "inconclusive"} {
		p.Measurement = feedbackImprovementMeasurement{Outcome: outcome}
		if err := validateFeedbackImprovement(p); err == nil {
			t.Fatalf("%s without report accepted", outcome)
		}
		p.Measurement.Report = "report.json"
		p.Measurement.Rubric = "rubric-v1"
		p.Measurement.Cohort = "fresh-heldout"
		if err := validateFeedbackImprovement(p); err != nil {
			t.Fatalf("%s with evidence: %v", outcome, err)
		}
	}
	p.SingleIssueReason = ""
	p.Sources = []feedbackImprovementSource{{Kind: "note", Ref: "feedback/agents/same.md"}, {Kind: "note", Ref: "feedback/agents/same.md"}, {Kind: "note", Ref: "feedback/agents/same.md"}}
	if err := validateFeedbackImprovement(p); err == nil {
		t.Fatal("duplicate citations inflated recurrence")
	}
}
func TestFeedbackImprovementCLIReadOnlyAndEdits(t *testing.T) {
	repo := t.TempDir()
	vault := filepath.Join(repo, ".tusker")
	input := filepath.Join(repo, "proposal.json")
	raw, _ := json.Marshal(feedbackImprovementFixture())
	if err := os.WriteFile(input, raw, 0600); err != nil {
		t.Fatal(err)
	}
	args := Args{"vault": vault, "file": input, "actor": "agent:test"}
	if err := feedbackImprovementCmd(args, "add"); err != nil {
		t.Fatal(err)
	}
	items, err := listFeedbackImprovements(vault, repo)
	if err != nil || len(items) != 1 {
		t.Fatalf("items=%+v err=%v", items, err)
	}
	path := feedbackImprovementPath(vault, items[0].ID)
	before, _ := os.ReadFile(path)
	if err := feedbackImprovementCmd(args, "list"); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("list rewrote proposal")
	}
	items[0].SmallestChange = "Use one existing receipt matcher"
	raw, _ = json.Marshal(items[0])
	if err := os.WriteFile(input, raw, 0600); err != nil {
		t.Fatal(err)
	}
	args["_pos0"] = items[0].ID
	if err := feedbackImprovementCmd(args, "update"); err != nil {
		t.Fatal(err)
	}
}

func TestFeedbackImprovementSourceChangesAndEffectPersistence(t *testing.T) {
	repo := t.TempDir()
	vault := filepath.Join(repo, ".tusker")
	p, err := writeFeedbackImprovement(vault, repo, "", feedbackImprovementFixture(), "agent:test")
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(vault, filepath.FromSlash(p.Sources[0].Ref))
	if err := writeText(source, "context: changed source\nfriction: different issue\nproduct-idea: replace reviewed text\nimpact: none\nrelated: WMI-T-0009\n"); err != nil {
		t.Fatal(err)
	}
	items, err := listFeedbackImprovements(vault, repo)
	if err != nil {
		t.Fatal(err)
	}
	if items[0].Problem != p.Problem || items[0].SmallestChange != p.SmallestChange || items[0].Revision != p.Revision {
		t.Fatal("source changes silently rewrote proposal")
	}
	for _, outcome := range []string{"inconclusive", "regressed"} {
		p.Measurement = feedbackImprovementMeasurement{Outcome: outcome, Report: "comparison.json", Rubric: "quality-v1", Cohort: "fresh-tasks"}
		p, err = writeFeedbackImprovement(vault, repo, p.ID, p, "agent:test")
		if err != nil {
			t.Fatal(err)
		}
		got, err := readFeedbackImprovement(feedbackImprovementPath(vault, p.ID))
		if err != nil {
			t.Fatal(err)
		}
		if got.Measurement.Outcome != outcome || got.Review.Decision != "pending" || got.Application != nil {
			t.Fatalf("effect was collapsed into review/application: %+v", got)
		}
	}
}

func TestFeedbackImprovementRefusesSymlinkedFeedbackAncestor(t *testing.T) {
	repo := t.TempDir()
	vault := filepath.Join(repo, ".tusker")
	outside := t.TempDir()
	if err := os.MkdirAll(vault, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(vault, "feedback")); err != nil {
		t.Fatal(err)
	}
	p := feedbackImprovementFixture()
	if _, err := writeFeedbackImprovement(vault, repo, "", p, "agent:test"); err == nil {
		t.Fatal("add followed symlinked feedback directory")
	}
	if _, err := os.Stat(filepath.Join(outside, "improvements")); !os.IsNotExist(err) {
		t.Fatalf("add created outside improvements: %v", err)
	}
	if _, err := listFeedbackImprovements(vault, repo); err == nil {
		t.Fatal("list followed symlinked feedback directory")
	}
	// Put a valid proposal outside: neither update nor list may follow it.
	other, err := writeFeedbackImprovement(outside, repo, "", p, "agent:test")
	if err != nil {
		t.Fatal(err)
	}
	source := feedbackImprovementPath(outside, other.ID)
	raw, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	// The external fixture's storage is feedback/improvements; expose the actual
	// improvements directory at the selected vault's symlink destination.
	if err := os.MkdirAll(filepath.Join(outside, "improvements"), 0755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(outside, "improvements", other.ID+".md")
	if err := os.WriteFile(target, raw, 0644); err != nil {
		t.Fatal(err)
	}
	other.SmallestChange = "Unauthorized external replacement"
	if _, err := writeFeedbackImprovement(vault, repo, other.ID, other, "agent:test"); err == nil {
		t.Fatal("update followed symlinked feedback directory")
	}
	after, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(raw) {
		t.Fatal("external proposal was changed")
	}
	if _, err := listFeedbackImprovements(vault, repo); err == nil {
		t.Fatal("list read external proposals")
	}
}

func TestFeedbackImprovementPublicArgvAddUpdateList(t *testing.T) {
	repo := t.TempDir()
	vault := filepath.Join(repo, ".tusker")
	input := filepath.Join(repo, "proposal.json")
	raw, err := json.Marshal(feedbackImprovementFixture())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(input, raw, 0600); err != nil {
		t.Fatal(err)
	}
	output, code, err := feedbackPublicRun(t, "feedback", "improvement", "add", "--vault", vault, "--file", input, "--actor", "agent:test", "--json")
	if code != 0 || err != nil {
		t.Fatalf("public add: code=%d err=%v output=%s", code, err, output)
	}
	var proposal feedbackImprovement
	if err := json.Unmarshal([]byte(output), &proposal); err != nil {
		t.Fatal(err)
	}
	if proposal.ID == "" || proposal.Revision == "" {
		t.Fatalf("add did not create proposal: %s", output)
	}
	proposal.SmallestChange = "Reuse the existing receipt matcher"
	raw, err = json.Marshal(proposal)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(input, raw, 0600); err != nil {
		t.Fatal(err)
	}
	output, code, err = feedbackPublicRun(t, "feedback", "improvement", "update", proposal.ID, "--vault", vault, "--file", input, "--actor", "agent:test", "--json")
	if code != 0 || err != nil {
		t.Fatalf("public update: code=%d err=%v output=%s", code, err, output)
	}
	var updated feedbackImprovement
	if err := json.Unmarshal([]byte(output), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.ID != proposal.ID || updated.Revision == proposal.Revision || updated.SmallestChange != proposal.SmallestChange {
		t.Fatalf("public update lost identity or positional id: %s", output)
	}
	before := feedbackPublicSnapshot(t, vault)
	output, code, err = feedbackPublicRun(t, "feedback", "improvement", "list", "--vault", vault, "--json")
	if code != 0 || err != nil {
		t.Fatalf("public list: code=%d err=%v output=%s", code, err, output)
	}
	var items []feedbackImprovement
	if err := json.Unmarshal([]byte(output), &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != proposal.ID || items[0].SmallestChange != proposal.SmallestChange {
		t.Fatalf("public list: %s", output)
	}
	after := feedbackPublicSnapshot(t, vault)
	if len(before) != len(after) {
		t.Fatal("public list created files")
	}
	for path, content := range before {
		if after[path] != content {
			t.Fatalf("public list changed %s", path)
		}
	}
}

func TestFeedbackImprovementPublicAddFullValidation(t *testing.T) {
	vault := filepath.Join(t.TempDir(), ".tusker")
	if err := bootstrap(Args{"vault": vault, "quiet": "true"}); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(filepath.Dir(vault), "proposal.json")
	raw, err := json.Marshal(feedbackImprovementFixture())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(input, raw, 0600); err != nil {
		t.Fatal(err)
	}
	output, code, err := feedbackPublicRun(t, "feedback", "improvement", "add", "--vault", vault, "--file", input, "--actor", "agent:test", "--json")
	if code != 0 || err != nil {
		t.Fatalf("public add code=%d err=%v output=%s", code, err, output)
	}
	var p feedbackImprovement
	if err := json.Unmarshal([]byte(output), &p); err != nil {
		t.Fatal(err)
	}
	validate := func() (string, int, error) {
		var code int
		var err error
		output := captureStdout(t, func() { code, err = validateCmd(Args{"vault": vault, "json": "true"}) })
		return output, code, err
	}
	output, code, err = validate()
	if code != 0 || err != nil {
		t.Fatalf("new public proposal fails full validation code=%d err=%v output=%s", code, err, output)
	}
	path := feedbackImprovementPath(vault, p.ID)
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name      string
		content   func() string
		misplaced bool
	}{
		{name: "frontmatter schema", content: func() string {
			return strings.Replace(string(original), "schema: "+feedbackImprovementSchema, "schema: tusker.feedback-improvement/v2", 1)
		}},
		{name: "frontmatter kind", content: func() string { return strings.Replace(string(original), "kind: feedback_improvement", "kind: task", 1) }},
		{name: "malformed JSON", content: func() string {
			return "---\nschema: " + feedbackImprovementSchema + "\nkind: feedback_improvement\n---\n{broken\n"
		}},
		{name: "required proposal content", content: func() string {
			copy := p
			copy.SmallestChange = ""
			body, _ := json.Marshal(copy)
			return "---\nschema: " + feedbackImprovementSchema + "\nkind: feedback_improvement\n---\n" + string(body)
		}},
		{name: "wrong project", content: func() string {
			copy := p
			copy.ProjectKey = "/another/project"
			body, _ := json.Marshal(copy)
			return "---\nschema: " + feedbackImprovementSchema + "\nkind: feedback_improvement\n---\n" + string(body)
		}},
		{name: "misplaced proposal", content: func() string { return string(original) }, misplaced: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			target := path
			if tc.misplaced {
				target = filepath.Join(vault, "knowledge", "misplaced-improvement.md")
			}
			if err := writeText(target, tc.content()); err != nil {
				t.Fatal(err)
			}
			output, code, err := validate()
			if err != nil {
				t.Fatal(err)
			}
			if code == 0 || !strings.Contains(output, "FEEDBACK_IMPROVEMENT_INVALID") {
				t.Fatalf("invalid proposal escaped full validation: code=%d output=%s", code, output)
			}
			if tc.misplaced {
				if err := os.Remove(target); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(path, original, 0644); err != nil {
				t.Fatal(err)
			}
		})
	}
}
