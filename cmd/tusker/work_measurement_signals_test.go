package main

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

func TestWorkMeasurementSignalsEvidence(t *testing.T) {
	command := func(id, kind, outcome, fingerprint string) WorkMeasurementCommandObservation {
		return WorkMeasurementCommandObservation{ID: id, ProjectID: "TUSKER", TaskID: "WMI-T-0007", AttemptID: "a", Intent: "tusker done WMI-T-0007", Kind: kind, Outcome: outcome, InputFingerprint: fingerprint, Sources: []WorkMeasurementSource{{ProjectID: "TUSKER", File: "selected.jsonl", EventID: id, StartLine: 1, Availability: "observed"}}}
	}
	tests := []struct {
		name     string
		commands []WorkMeasurementCommandObservation
		rule     string
		want     int
	}{
		{"identical failures", []WorkMeasurementCommandObservation{command("1", "tusker", "failure", ""), command("2", "tusker", "failure", "")}, "repeated_failure", 1},
		{"duplicate import", []WorkMeasurementCommandObservation{command("1", "tusker", "failure", ""), command("1", "tusker", "failure", "")}, "repeated_failure", 0},
		{"successful changed retry", []WorkMeasurementCommandObservation{command("1", "tusker", "failure", "old"), command("2", "tusker", "success", "new")}, "repeated_failure", 0},
		{"closeout retry", []WorkMeasurementCommandObservation{command("1", "closeout", "failure", "old"), command("2", "closeout", "success", "new")}, "closeout_retry", 1},
		{"successful closeouts", []WorkMeasurementCommandObservation{command("1", "closeout", "success", "old"), command("2", "closeout", "success", "new")}, "closeout_retry", 0},
		{"same fingerprint", []WorkMeasurementCommandObservation{command("1", "verification", "success", "source-env-deps"), command("2", "verification", "success", "source-env-deps")}, "suspected_repeat", 1},
		{"source changed", []WorkMeasurementCommandObservation{command("1", "verification", "success", "old"), command("2", "verification", "success", "new")}, "suspected_repeat", 0},
		{"dependency changed", []WorkMeasurementCommandObservation{command("1", "verification", "success", "source-env-deps1"), command("2", "verification", "success", "source-env-deps2")}, "suspected_repeat", 0},
		{"unknown fingerprint", []WorkMeasurementCommandObservation{command("1", "verification", "success", ""), command("2", "verification", "success", "")}, "suspected_repeat", 0},
		{"recovery", []WorkMeasurementCommandObservation{command("1", "verification", "success", "same"), command("2", "verification", "failure", "same"), command("3", "verification", "success", "same")}, "suspected_repeat", 0},
		{"prior repeat survives change", []WorkMeasurementCommandObservation{command("1", "verification", "success", "same"), command("2", "verification", "success", "same"), command("3", "verification", "success", "changed")}, "suspected_repeat", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := WorkMeasurement{ProjectID: "TUSKER", CapturedAt: time.Date(2026, 11, 6, 0, 0, 0, 0, time.UTC), Commands: tt.commands}
			before, _ := json.Marshal(m)
			result := DeriveWorkMeasurementSignals(m)
			after, _ := json.Marshal(m)
			if string(before) != string(after) {
				t.Fatal("derivation mutated inputs")
			}
			if !reflect.DeepEqual(result, DeriveWorkMeasurementSignals(m)) {
				t.Fatal("replay changed output")
			}
			count := 0
			for _, signal := range result.Signals {
				if issues := validateFeedbackSignal(signal); len(issues) > 0 {
					t.Fatalf("invalid signal: %+v", issues)
				}
				if signal.ObservedFacts["rule"] == tt.rule {
					count++
				}
				if signal.ObservedFacts["waste_established"] != false {
					t.Fatal("waste claim")
				}
			}
			if count != tt.want {
				t.Fatalf("%s count=%d want=%d: %+v", tt.rule, count, tt.want, result)
			}
			if len(result.Explanations) == 0 {
				t.Fatal("missing non-trigger explanations")
			}
		})
	}
	t.Run("copied event source", func(t *testing.T) {
		a, b := command("same-event", "tusker", "failure", ""), command("same-event", "tusker", "failure", "")
		b.Sources[0].File = "import-copy.jsonl"
		result := DeriveWorkMeasurementSignals(WorkMeasurement{ProjectID: "TUSKER", Commands: []WorkMeasurementCommandObservation{a, b}})
		if len(result.Signals) != 0 {
			t.Fatalf("copied import multiplied events: %+v", result)
		}
	})
	t.Run("distinct attempts keep provenance", func(t *testing.T) {
		a, b := command("1", "tusker", "failure", ""), command("2", "tusker", "failure", "")
		b.AttemptID = "b"
		result := DeriveWorkMeasurementSignals(WorkMeasurement{ProjectID: "TUSKER", Commands: []WorkMeasurementCommandObservation{a, b}})
		if len(result.Signals) != 1 || len(result.Signals[0].Occurrences) != 2 || result.Signals[0].Occurrences[1].AttemptID != "b" {
			t.Fatalf("lost attempt identity: %+v", result)
		}
	})
}

func TestWorkMeasurementSignalsQuotesAndRework(t *testing.T) {
	m := WorkMeasurement{ProjectID: "TUSKER", Diagnostics: []string{"tusker done failed twice; rework required"}, Tasks: []WorkMeasurementTask{{TaskID: "WMI-T-0007", Diagnostics: []string{"review -> active"}}}}
	if got := DeriveWorkMeasurementSignals(m); len(got.Signals) != 0 {
		t.Fatalf("prose produced signals: %+v", got)
	}
	r := WorkMeasurementReworkObservation{ID: "transition-1", ProjectID: "TUSKER", TaskID: "WMI-T-0007", From: "review", To: "active", Sources: []WorkMeasurementSource{{File: "events.jsonl", EventID: "transition-1"}}}
	m.Rework = []WorkMeasurementReworkObservation{r, r}
	got := DeriveWorkMeasurementSignals(m)
	if len(got.Signals) != 1 {
		t.Fatalf("rework dedup failed: %+v", got)
	}
	if issues := validateFeedbackSignal(got.Signals[0]); len(issues) > 0 {
		t.Fatalf("invalid rework: %+v", issues)
	}
	m.Rework[0].From = "backlog"
	m.Rework = m.Rework[:1]
	if len(DeriveWorkMeasurementSignals(m).Signals) != 0 {
		t.Fatal("ordinary start classified as rework")
	}
}
