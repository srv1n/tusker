package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// InputFingerprint is populated only when relevant source, dependency and
// environment identities are all known. A command hash is not an input hash.
type WorkMeasurementCommandObservation struct {
	ID               string                  `json:"id"`
	ProjectID        string                  `json:"project_id"`
	TaskID           string                  `json:"task_id,omitempty"`
	AttemptID        string                  `json:"attempt_id,omitempty"`
	Intent           string                  `json:"intent"`
	Kind             string                  `json:"kind"`
	Outcome          string                  `json:"outcome"`
	InputFingerprint string                  `json:"input_fingerprint,omitempty"`
	Sources          []WorkMeasurementSource `json:"sources"`
}

type WorkMeasurementReworkObservation struct {
	ID        string                  `json:"id"`
	ProjectID string                  `json:"project_id"`
	TaskID    string                  `json:"task_id"`
	AttemptID string                  `json:"attempt_id,omitempty"`
	From      string                  `json:"from"`
	To        string                  `json:"to"`
	Sources   []WorkMeasurementSource `json:"sources"`
}

type WorkMeasurementSignalExplanation struct {
	Rule          string                  `json:"rule"`
	Version       string                  `json:"version"`
	State         string                  `json:"state"`
	Reason        string                  `json:"reason"`
	OccurrenceIDs []string                `json:"occurrence_ids"`
	Sources       []WorkMeasurementSource `json:"sources"`
}

type WorkMeasurementSignals struct {
	Schema       string                             `json:"schema"`
	Threshold    int                                `json:"threshold"`
	Signals      []feedbackSignal                   `json:"signals"`
	Explanations []WorkMeasurementSignalExplanation `json:"explanations"`
}

// DeriveWorkMeasurementSignals reads captured observations only, never messages
// or diagnostics. Results are investigation leads, not waste determinations.
func DeriveWorkMeasurementSignals(m WorkMeasurement) WorkMeasurementSignals {
	out := WorkMeasurementSignals{Schema: "tusker.work-measurement-signals/v1", Threshold: 2, Signals: []feedbackSignal{}, Explanations: []WorkMeasurementSignalExplanation{}}
	groups := map[string][]WorkMeasurementCommandObservation{}
	seen := map[string]bool{}
	segments := map[string]int{}
	previous := map[string]WorkMeasurementCommandObservation{}
	for _, c := range m.Commands {
		if c.ProjectID != m.ProjectID || c.ID == "" || len(c.Sources) == 0 || strings.TrimSpace(c.Intent) == "" {
			continue
		}
		key := workSignalOccurrenceKey(c.ProjectID, c.ID, c.Sources)
		if seen[key] {
			continue
		}
		seen[key] = true
		c.Intent = strings.TrimSpace(c.Intent)
		// Keep exact normalized argument identity. Never lowercase paths or strip flags.
		scope := c.ProjectID + "\x00" + c.TaskID + "\x00" + c.Intent
		rule := ""
		if c.Outcome == "failure" && (c.Kind == "tusker" || c.Kind == "closeout") {
			rule = "repeated_failure"
		}
		if c.Kind == "closeout" && (c.Outcome == "failure" || c.Outcome == "success") {
			groups["closeout_retry\x00"+scope] = append(groups["closeout_retry\x00"+scope], c)
		}
		if rule != "" {
			groups[rule+"\x00"+scope] = append(groups[rule+"\x00"+scope], c)
		}
		if c.Kind == "verification" {
			reason := "observed result does not establish a successful unchanged rerun"
			state := "not_triggered"
			if c.InputFingerprint == "" {
				state = "unknown"
				reason = "relevant input fingerprint unavailable; repetition cannot imply waste"
			}
			out.Explanations = append(out.Explanations, WorkMeasurementSignalExplanation{Rule: "suspected_repeat", Version: "1", State: state, Reason: reason, OccurrenceIDs: []string{c.ID}, Sources: c.Sources})
			// Attempt boundaries and intervening failures/recovered runs are separate segments.
			verificationKey := "suspected_repeat\x00" + scope + "\x00" + c.AttemptID
			prior, ok := previous[verificationKey]
			if c.Outcome != "success" || c.InputFingerprint == "" || !ok || prior.Outcome != "success" || prior.InputFingerprint != c.InputFingerprint {
				segments[verificationKey]++
			}
			previous[verificationKey] = c
			if c.Outcome != "success" || c.InputFingerprint == "" {
				continue
			}
			segmentKey := verificationKey + "\x00" + fmt.Sprint(segments[verificationKey])
			groups[segmentKey] = append(groups[segmentKey], c)
		}
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		group := groups[key]
		rule := strings.Split(key, "\x00")[0]
		ids := []string{}
		sources := []WorkMeasurementSource{}
		occurrences := []feedbackSignalOccurrence{}
		for _, c := range group {
			ids = append(ids, c.ID)
			sources = append(sources, c.Sources...)
			occurrences = append(occurrences, feedbackSignalOccurrence{Project: c.ProjectID, TaskID: c.TaskID, AttemptID: c.AttemptID, Source: "work_measurement", SignalID: c.ID, SourcePath: c.Sources[0].File})
		}
		state, reason := "not_triggered", "fewer than two unique observed occurrences"
		hasFailure := false
		for _, c := range group {
			if c.Outcome == "failure" {
				hasFailure = true
			}
		}
		if rule == "closeout_retry" && !hasFailure {
			reason = "successful closeouts alone do not establish churn"
		}
		if len(group) >= out.Threshold && (rule != "closeout_retry" || hasFailure) {
			state = "triggered"
			reason = "matching observed occurrences; investigate context before judging waste"
			category := "cli_friction"
			if rule == "closeout_retry" {
				category = "closeout_churn"
			}
			if rule == "suspected_repeat" {
				category = "workflow_repeat"
			}
			// Identity depends on sorted source occurrences rather than import order.
			sort.Strings(ids)
			date := m.CapturedAt.UTC().Format("2006-01-02")
			signal := completeFeedbackSignal(feedbackSignal{Date: date, Project: m.ProjectID, TaskID: group[0].TaskID, Source: "work_measurement", Category: category, Severity: "P3", Confidence: "high", DedupeKey: feedbackSignalHash(rule + strings.Join(ids, "|")), Summary: rule + ": observed matching command occurrences; investigation only", ObservedFacts: map[string]any{"rule": rule, "version": "1", "count": len(group), "threshold": out.Threshold, "intent_id": feedbackSignalHash(group[0].Intent), "waste_established": false}, Occurrences: occurrences})
			if len(validateFeedbackSignal(signal)) == 0 {
				out.Signals = append(out.Signals, signal)
			}
		}
		out.Explanations = append(out.Explanations, WorkMeasurementSignalExplanation{Rule: rule, Version: "1", State: state, Reason: reason, OccurrenceIDs: ids, Sources: sources})
	}
	for _, r := range m.Rework {
		if r.ProjectID != m.ProjectID || r.ID == "" || r.TaskID == "" || len(r.Sources) == 0 {
			continue
		}
		key := workSignalOccurrenceKey(r.ProjectID, r.ID, r.Sources)
		if seen[key] {
			continue
		}
		seen[key] = true
		from := r.From
		to := r.To
		if !(from == "review" || from == "closed" || from == "done") || !(to == "active" || to == "in_progress" || to == "backlog") {
			continue
		}
		signal := completeFeedbackSignal(feedbackSignal{Date: m.CapturedAt.UTC().Format("2006-01-02"), Project: m.ProjectID, TaskID: r.TaskID, AttemptID: r.AttemptID, Source: "work_measurement", Category: "review_loop", Severity: "P3", Confidence: "high", DedupeKey: feedbackSignalHash("rework" + key), Summary: "Observed lifecycle transition back to implementation; investigation only", ObservedFacts: map[string]any{"rule": "rework_transition", "version": "1", "from": from, "to": to, "count": 1, "waste_established": false}, Occurrences: []feedbackSignalOccurrence{{Project: r.ProjectID, TaskID: r.TaskID, AttemptID: r.AttemptID, Source: "work_measurement", SignalID: r.ID, SourcePath: r.Sources[0].File}}})
		if len(validateFeedbackSignal(signal)) == 0 {
			out.Signals = append(out.Signals, signal)
		}
		out.Explanations = append(out.Explanations, WorkMeasurementSignalExplanation{Rule: "rework_transition", Version: "1", State: "triggered", Reason: "observed lifecycle transition", OccurrenceIDs: []string{r.ID}, Sources: r.Sources})
	}
	if len(m.Commands) == 0 {
		out.Explanations = append(out.Explanations, WorkMeasurementSignalExplanation{Rule: "command_rules", Version: "1", State: "unknown", Reason: "no captured structured command observations"})
	}
	if len(m.Rework) == 0 {
		out.Explanations = append(out.Explanations, WorkMeasurementSignalExplanation{Rule: "rework_transition", Version: "1", State: "unknown", Reason: "no captured lifecycle transitions"})
	}
	sort.Slice(out.Signals, func(i, j int) bool { return out.Signals[i].ID < out.Signals[j].ID })
	sort.Slice(out.Explanations, func(i, j int) bool {
		a, _ := json.Marshal(out.Explanations[i])
		b, _ := json.Marshal(out.Explanations[j])
		return string(a) < string(b)
	})
	return out
}

func workSignalOccurrenceKey(project, id string, sources []WorkMeasurementSource) string {
	// Producers supply source occurrence IDs (provider/session/call for tools).
	// A copied/imported source file must not create a second occurrence.
	return project + "\x00" + id
}
