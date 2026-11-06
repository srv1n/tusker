package main

import (
	"encoding/json"
	"os"
	"testing"
)

func wmTestBool(v bool) *bool { return &v }
func wmTestUsage(id, semantics string, n float64) WorkMeasurementUsage {
	return WorkMeasurementUsage{ID: id, Scope: "a", Model: "model", Semantics: semantics, TotalTokens: wmObserved(n), InputTokens: wmObserved(n), OutputTokens: wmObserved(0), CachedInputTokens: wmObserved(0)}
}
func wmTestReport(us ...WorkMeasurementUsage) WorkMeasurement {
	return WorkMeasurement{ProjectID: "p", TaskIDs: []string{"APP-T-0001"}, Complete: true, Tasks: []WorkMeasurementTask{{TaskID: "APP-T-0001", State: "done", Attempts: []WorkMeasurementAttempt{{AttemptID: "a", Usage: us}}}}}
}
func wmAssertValue(t *testing.T, v WorkMeasurementValue, want float64) {
	t.Helper()
	if v.Value == nil || *v.Value != want {
		t.Fatalf("value = %#v, want %g", v, want)
	}
}
func TestWorkMeasurementMetricsArithmetic(t *testing.T) {
	var f struct {
		Cumulative    []float64 `json:"cumulative"`
		ExpectedTotal float64   `json:"expected_total"`
		Input         float64   `json:"input"`
		CachedInput   float64   `json:"cached_input"`
		Output        float64   `json:"output"`
		Rates         []float64 `json:"rates"`
		ExpectedAPI   float64   `json:"expected_api_usd"`
	}
	b, err := os.ReadFile("testdata/work_measurement/reports/arithmetic.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	us := []WorkMeasurementUsage{}
	for i, n := range f.Cumulative {
		us = append(us, wmTestUsage(string(rune('a'+i)), "cumulative", n))
	}
	r := wmTestReport(us...)
	m := BuildWorkMeasurementMetrics(r, nil)
	wmAssertValue(t, m.Tokens, f.ExpectedTotal)
	// Repeated ingestion of the same observations cannot change a total.
	r.Tasks[0].Attempts[0].Usage = append(r.Tasks[0].Attempts[0].Usage, us...)
	wmAssertValue(t, BuildWorkMeasurementMetrics(r, nil).Tokens, f.ExpectedTotal)
	u := wmTestUsage("price", "delta", f.Input+f.Output)
	u.InputTokens = wmObserved(f.Input)
	u.OutputTokens = wmObserved(f.Output)
	u.CachedInputTokens = wmObserved(f.CachedInput)
	p := &WorkMeasurementPrices{Version: "fixture", Date: "2026-11-06", Models: map[string]WorkMeasurementPrice{"model": {InputUSDPerMillion: &f.Rates[0], CachedInputUSDPerMillion: &f.Rates[1], OutputUSDPerMillion: &f.Rates[2]}}}
	r = wmTestReport(u)
	r.Tasks[0].ReviewAccepted = wmTestBool(true)
	m = BuildWorkMeasurementMetrics(r, p)
	wmAssertValue(t, m.APIEquivalentUSD, f.ExpectedAPI)
	wmAssertValue(t, m.CostPerAcceptedOutcome, f.ExpectedAPI)
	r.Tasks[0].ReviewAccepted = wmTestBool(false)
	if BuildWorkMeasurementMetrics(r, p).CostPerAcceptedOutcome.Value != nil {
		t.Fatal("zero accepted outcomes became a unit cost")
	}
	r.Tasks[0].ReviewAccepted = nil
	if BuildWorkMeasurementMetrics(r, p).AcceptedOutcomes.Value != nil {
		t.Fatal("closed state became independent acceptance")
	}
	u.CachedInputTokens = wmUnknown("cache unknown")
	r = wmTestReport(u)
	if BuildWorkMeasurementMetrics(r, p).APIEquivalentUSD.Value != nil {
		t.Fatal("missing cache semantics became an estimate")
	}
}
func TestWorkMeasurementMetricsUnknownZeroOverlap(t *testing.T) {
	m := BuildWorkMeasurementMetrics(wmTestReport(), nil)
	if m.Tokens.Value != nil || m.APIEquivalentUSD.Value != nil {
		t.Fatal("missing usage or prices became zero")
	}
	r := wmTestReport(wmTestUsage("zero", "delta", 0))
	wmAssertValue(t, BuildWorkMeasurementMetrics(r, nil).Tokens, 0)
	parent := wmTestUsage("parent", "delta", 100)
	child := wmTestUsage("child", "delta", 30)
	r = wmTestReport(parent)
	r.Tasks[0].Attempts = append(r.Tasks[0].Attempts, WorkMeasurementAttempt{AttemptID: "b", ParentAttemptID: "a", Usage: []WorkMeasurementUsage{child}})
	if BuildWorkMeasurementMetrics(r, nil).Tokens.Value != nil {
		t.Fatal("overlap became precise total")
	}
	r.Tasks[0].Attempts[0].Usage[0].Accounting = "parent_inclusive"
	wmAssertValue(t, BuildWorkMeasurementMetrics(r, nil).Tokens, 100)
	// Conflicting duplicates cannot be silently first-wins.
	r = wmTestReport(wmTestUsage("same", "delta", 10), wmTestUsage("same", "delta", 20))
	if BuildWorkMeasurementMetrics(r, nil).Tokens.Value != nil {
		t.Fatal("conflicting duplicate accepted")
	}
	r = wmTestReport(wmTestUsage("c", "cumulative", 10), wmTestUsage("d", "delta", 10))
	if BuildWorkMeasurementMetrics(r, nil).Tokens.Value != nil {
		t.Fatal("mixed counters double counted")
	}
}
func TestWorkMeasurementMetricsTimeAndHumans(t *testing.T) {
	r := wmTestReport(wmTestUsage("a", "delta", 1))
	a := &r.Tasks[0].Attempts[0]
	a.Provider = "codex"
	a.SessionID = "s"
	a.StartedAt = "2026-11-05T00:00:00Z"
	a.FinishedAt = "2026-11-06T00:00:00Z"
	m := BuildWorkMeasurementMetrics(r, nil)
	if m.ActiveSeconds.Value != nil {
		t.Fatal("session span became active work")
	}
	r.Tasks[0].CreatedAt = "2026-11-05T23:59:00Z"
	r.Tasks[0].ClosedAt = "2026-11-06T00:03:00Z"
	a.ActiveIntervals = []WorkMeasurementInterval{{Start: "2026-11-05T23:59:00Z", End: "2026-11-06T00:01:00Z"}, {Start: "2026-11-06T00:00:00Z", End: "2026-11-06T00:02:00Z"}}
	r.Transcripts = []WorkMeasurementTranscript{{Provider: "codex", SessionID: "s", Complete: true, TaskIDs: r.TaskIDs, Attribution: WorkMeasurementAttribution{State: "linked"}, HumanTurns: wmObserved(3)}}
	m = BuildWorkMeasurementMetrics(r, nil)
	wmAssertValue(t, m.CalendarSeconds, 240)
	wmAssertValue(t, m.ActiveSeconds, 180)
	wmAssertValue(t, m.HumanTurns, 3)
	if m.HumanRescue.Value != nil {
		t.Fatal("turn count inferred rescue classification")
	}
	a.ActiveIntervals[0].End = "2026-11-05T23:58:00Z"
	if BuildWorkMeasurementMetrics(r, nil).ActiveSeconds.Value != nil {
		t.Fatal("clock skew became duration")
	}
	r.Transcripts[0].Attribution.State = "candidate"
	if BuildWorkMeasurementMetrics(r, nil).HumanTurns.Value != nil {
		t.Fatal("heuristic task mention attributed human turns")
	}
}

func TestWorkMeasurementMetricsCommandsScoped(t *testing.T) {
	r := wmTestReport()
	r.Commands = []WorkMeasurementCommandObservation{{ID: "one", ProjectID: "p", TaskID: "APP-T-0001", Kind: "tusker", Intent: "rtk proxy tusker show APP-T-0001", Outcome: "success", Sources: []WorkMeasurementSource{{File: "selected.jsonl"}}}, {ID: "outside", ProjectID: "p", TaskID: "OTHER-T-0001", Kind: "tusker", Intent: "tusker show OTHER-T-0001", Outcome: "failure", Sources: []WorkMeasurementSource{{File: "selected.jsonl"}}}}
	m := BuildWorkMeasurementMetrics(r, nil)
	wmAssertValue(t, m.TuskerCommands, 1)
	wmAssertValue(t, m.CommandFailures, 0)
	if m.CommandRetries.Value != nil || m.CommandDurationSeconds.Value != nil {
		t.Fatal("uncaptured command fields became zero")
	}
	r.Transcripts = []WorkMeasurementTranscript{{SessionID: "unlinked", Complete: true, Attribution: WorkMeasurementAttribution{State: "unlinked"}, HumanTurns: wmObserved(7)}}
	if BuildWorkMeasurementMetrics(r, nil).HumanTurns.Value != nil {
		t.Fatal("unlinked human turns became measured zero")
	}
	r.Transcripts[0].TaskIDs = r.TaskIDs
	r.Transcripts[0].Attribution.State = "linked"
	r.Transcripts[0].Complete = false
	if BuildWorkMeasurementMetrics(r, nil).HumanTurns.Value != nil {
		t.Fatal("partial human coverage became precise")
	}
}

func TestWorkMeasurementMetricsAvailabilityIsEvidence(t *testing.T) {
	r := wmTestReport(wmTestUsage("u", "delta", 10))
	r.Tasks[0].Attempts[0].Usage[0].TotalTokens.Availability = "unknown"
	if BuildWorkMeasurementMetrics(r, nil).Tokens.Value != nil {
		t.Fatal("unknown availability with pointer became observed tokens")
	}
	r.Transcripts = []WorkMeasurementTranscript{{Provider: "codex", SessionID: "s", Complete: true, TaskIDs: r.TaskIDs, Attribution: WorkMeasurementAttribution{State: "linked"}, HumanTurns: WorkMeasurementValue{Value: wmObserved(4).Value, Availability: "unknown"}}}
	if BuildWorkMeasurementMetrics(r, nil).HumanTurns.Value != nil {
		t.Fatal("unknown availability with pointer became observed human turns")
	}
}

func TestWorkMeasurementHumanTurnsRequiresCohortSessionCoverage(t *testing.T) {
	complete := WorkMeasurementTranscript{Provider: "codex", SessionID: "s", Complete: true, TaskIDs: []string{"APP-T-0001"}, Attribution: WorkMeasurementAttribution{State: "linked"}, HumanTurns: wmObserved(3)}
	report := func() WorkMeasurement {
		r := wmTestReport()
		r.Tasks[0].Attempts[0].Provider = "codex"
		r.Tasks[0].Attempts[0].SessionID = "s"
		r.Transcripts = []WorkMeasurementTranscript{complete}
		return r
	}
	wmAssertValue(t, BuildWorkMeasurementMetrics(report(), nil).HumanTurns, 3)
	t.Run("incomplete attempt inventory", func(t *testing.T) {
		r := report()
		r.Complete = false
		r.Tasks[0].Diagnostics = append(r.Tasks[0].Diagnostics, "attempt_bound_reached")
		if BuildWorkMeasurementMetrics(r, nil).HumanTurns.Value != nil {
			t.Fatal("bounded attempt inventory became complete human-turn coverage")
		}
	})
	t.Run("missing task transcript", func(t *testing.T) {
		r := report()
		r.TaskIDs = append(r.TaskIDs, "APP-T-0002")
		r.Tasks = append(r.Tasks, WorkMeasurementTask{TaskID: "APP-T-0002"})
		if BuildWorkMeasurementMetrics(r, nil).HumanTurns.Value != nil {
			t.Fatal("missing cohort task became complete coverage")
		}
	})
	t.Run("missing managed session transcript", func(t *testing.T) {
		r := report()
		r.Tasks[0].Attempts = append(r.Tasks[0].Attempts, WorkMeasurementAttempt{AttemptID: "other", Provider: "codex", SessionID: "other"})
		if BuildWorkMeasurementMetrics(r, nil).HumanTurns.Value != nil {
			t.Fatal("missing managed session became complete coverage")
		}
	})
	t.Run("missing managed session identity", func(t *testing.T) {
		r := report()
		r.Tasks[0].Attempts[0].SessionID = ""
		if BuildWorkMeasurementMetrics(r, nil).HumanTurns.Value != nil {
			t.Fatal("unidentified managed session became complete coverage")
		}
	})
	t.Run("missing transcript session identity", func(t *testing.T) {
		r := report()
		r.Transcripts[0].SessionID = ""
		if BuildWorkMeasurementMetrics(r, nil).HumanTurns.Value != nil {
			t.Fatal("unidentified transcript became complete coverage")
		}
	})
	t.Run("duplicate session", func(t *testing.T) {
		r := report()
		r.Transcripts = append(r.Transcripts, complete)
		wmAssertValue(t, BuildWorkMeasurementMetrics(r, nil).HumanTurns, 3)
		r.Transcripts[1].HumanTurns = wmObserved(4)
		if BuildWorkMeasurementMetrics(r, nil).HumanTurns.Value != nil {
			t.Fatal("conflicting duplicate session became exact coverage")
		}
	})
}
