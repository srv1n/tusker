package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"time"
)

// Prices are an explicit local snapshot, never a network lookup. Rates are USD per million tokens.
type WorkMeasurementPrices struct {
	Schema  string                          `json:"schema"`
	Version string                          `json:"version"`
	Date    string                          `json:"date"`
	Models  map[string]WorkMeasurementPrice `json:"models"`
}
type WorkMeasurementPrice struct {
	InputUSDPerMillion       *float64 `json:"input_usd_per_million"`
	OutputUSDPerMillion      *float64 `json:"output_usd_per_million"`
	CachedInputUSDPerMillion *float64 `json:"cached_input_usd_per_million"`
}
type WorkMeasurementInterval struct {
	Start   string                  `json:"start"`
	End     string                  `json:"end"`
	Sources []WorkMeasurementSource `json:"sources"`
}
type WorkMeasurementCommand struct {
	ID              string                  `json:"id"`
	Name            string                  `json:"name"`
	Failed          *bool                   `json:"failed"`
	Retry           *bool                   `json:"retry"`
	DurationSeconds WorkMeasurementValue    `json:"duration_seconds"`
	OutputBytes     WorkMeasurementValue    `json:"output_bytes"`
	Sources         []WorkMeasurementSource `json:"sources"`
}
type WorkMeasurementUsageGroup struct {
	Model             string               `json:"model"`
	Effort            string               `json:"effort"`
	InputTokens       WorkMeasurementValue `json:"input_tokens"`
	CachedInputTokens WorkMeasurementValue `json:"cached_input_tokens"`
	OutputTokens      WorkMeasurementValue `json:"output_tokens"`
	TotalTokens       WorkMeasurementValue `json:"total_tokens"`
}
type WorkMeasurementMetrics struct {
	CohortTasks            int                         `json:"cohort_tasks"`
	ClosedTasks            int                         `json:"closed_tasks"`
	UnresolvedTasks        int                         `json:"unresolved_tasks"`
	Attempts               int                         `json:"attempts"`
	AttemptsWithUsage      int                         `json:"attempts_with_usage"`
	AcceptedOutcomes       WorkMeasurementValue        `json:"accepted_outcomes"`
	CommandCheckedTasks    WorkMeasurementValue        `json:"command_checked_tasks"`
	LaterReworkTasks       WorkMeasurementValue        `json:"later_rework_tasks"`
	Tokens                 WorkMeasurementValue        `json:"tokens"`
	Usage                  []WorkMeasurementUsageGroup `json:"usage"`
	APIEquivalentUSD       WorkMeasurementValue        `json:"api_equivalent_usd"`
	ActualChargesUSD       WorkMeasurementValue        `json:"actual_charges_usd"`
	SubscriptionUsage      WorkMeasurementValue        `json:"subscription_usage"`
	CostPerAcceptedOutcome WorkMeasurementValue        `json:"cost_per_accepted_outcome"`
	CostNumerator          WorkMeasurementValue        `json:"cost_numerator_usd"`
	CostDenominator        WorkMeasurementValue        `json:"cost_denominator"`
	CalendarSeconds        WorkMeasurementValue        `json:"calendar_seconds"`
	ActiveSeconds          WorkMeasurementValue        `json:"active_seconds"`
	WaitingSeconds         WorkMeasurementValue        `json:"waiting_seconds"`
	UnknownGaps            string                      `json:"unknown_gaps"`
	HumanTurns             WorkMeasurementValue        `json:"human_turns"`
	HumanRescue            WorkMeasurementValue        `json:"human_rescue_turns"`
	TuskerCommands         WorkMeasurementValue        `json:"tusker_commands"`
	CommandFailures        WorkMeasurementValue        `json:"command_failures"`
	CommandRetries         WorkMeasurementValue        `json:"command_retries"`
	CommandDurationSeconds WorkMeasurementValue        `json:"command_duration_seconds"`
	CommandOutputBytes     WorkMeasurementValue        `json:"command_output_bytes"`
	Diagnostics            []string                    `json:"diagnostics"`
}

func wmUnknown(reason string) WorkMeasurementValue {
	return WorkMeasurementValue{Availability: "unknown", Reason: reason, Sources: []WorkMeasurementSource{}}
}
func wmObserved(v float64, refs ...WorkMeasurementSource) WorkMeasurementValue {
	return WorkMeasurementValue{Value: &v, Availability: "observed", Sources: refs}
}
func readWorkMeasurementPrices(path string) (*WorkMeasurementPrices, error) {
	if path == "" {
		return nil, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var p WorkMeasurementPrices
	if err = json.Unmarshal(b, &p); err != nil {
		return nil, err
	}
	if p.Schema != "tusker.work-measurement-prices/v1" || p.Version == "" {
		return nil, fmt.Errorf("prices require schema tusker.work-measurement-prices/v1 and version")
	}
	if _, err = time.Parse("2006-01-02", p.Date); err != nil {
		return nil, fmt.Errorf("prices require date YYYY-MM-DD")
	}
	for _, rate := range p.Models {
		for _, v := range []*float64{rate.InputUSDPerMillion, rate.OutputUSDPerMillion, rate.CachedInputUSDPerMillion} {
			if v != nil && (*v < 0 || math.IsNaN(*v) || math.IsInf(*v, 0)) {
				return nil, fmt.Errorf("price rates must be finite and nonnegative")
			}
		}
	}
	return &p, nil
}

// BuildWorkMeasurementMetrics retains unknowns rather than estimating unobserved work.
func BuildWorkMeasurementMetrics(r WorkMeasurement, p *WorkMeasurementPrices) WorkMeasurementMetrics {
	m := WorkMeasurementMetrics{CohortTasks: len(r.TaskIDs), Usage: []WorkMeasurementUsageGroup{}, Diagnostics: []string{}, UnknownGaps: "Unobserved gaps remain unknown; active and waiting intervals are not session spans."}
	unknown := wmUnknown("not captured by selected sources")
	m.ActualChargesUSD = unknown
	m.SubscriptionUsage = unknown
	m.HumanRescue = unknown
	m.AcceptedOutcomes = wmUnknown("independent review acceptance is not recorded for every task")
	m.CostPerAcceptedOutcome = wmUnknown("acceptance denominator or complete cost attribution unavailable")
	var records []WorkMeasurementUsage
	var active, waiting []WorkMeasurementInterval
	var commands []WorkMeasurementCommand
	var calendars []WorkMeasurementInterval
	accepted, checked, reworked := 0.0, 0.0, 0.0
	checkKnown, reworkKnown := len(r.Tasks) == len(r.TaskIDs), len(r.Tasks) == len(r.TaskIDs)
	acceptKnown := len(r.Tasks) == len(r.TaskIDs)
	overlap := false
	parents := map[string]WorkMeasurementAttempt{}
	for _, t := range r.Tasks {
		for _, a := range t.Attempts {
			parents[a.AttemptID] = a
		}
	}
	for _, t := range r.Tasks {
		if t.State == "done" || t.State == "closed" {
			m.ClosedTasks++
		} else {
			m.UnresolvedTasks++
		}
		if t.CommandChecks == nil {
			checkKnown = false
		} else if *t.CommandChecks {
			checked++
		}
		if t.LaterRework == nil {
			reworkKnown = false
		} else if *t.LaterRework {
			reworked++
		}
		if t.ReviewAccepted == nil {
			acceptKnown = false
		} else if *t.ReviewAccepted {
			accepted++
		}
		calendars = append(calendars, WorkMeasurementInterval{Start: t.CreatedAt, End: t.ClosedAt, Sources: t.Sources})
		for _, a := range t.Attempts {
			m.Attempts++
			if len(a.Usage) > 0 {
				m.AttemptsWithUsage++
			}
			include := true
			if a.ParentAttemptID != "" {
				if parent, ok := parents[a.ParentAttemptID]; ok && len(parent.Usage) > 0 {
					inclusive := true
					for _, u := range parent.Usage {
						if u.Accounting != "parent_inclusive" {
							inclusive = false
						}
					}
					if inclusive {
						include = false
					} else {
						overlap = true
					}
				}
			}
			if include {
				records = append(records, wmScopeUsage(a.Usage, a.AttemptID)...)
			}
			active = append(active, a.ActiveIntervals...)
			waiting = append(waiting, a.WaitingIntervals...)
			commands = append(commands, a.Commands...)
			if include && a.ParentAttemptID != "" && len(a.Usage) > 0 {
				known := true
				for _, u := range a.Usage {
					if u.Accounting != "child_exclusive" {
						known = false
					}
				}
				if !known {
					overlap = true
				}
			}
		}
	}
	if acceptKnown {
		m.AcceptedOutcomes = wmObserved(accepted)
	}
	m.CommandCheckedTasks = wmUnknown("command-check coverage unavailable")
	if checkKnown {
		m.CommandCheckedTasks = wmObserved(checked)
	}
	m.LaterReworkTasks = wmUnknown("later-rework coverage unavailable")
	if reworkKnown {
		m.LaterReworkTasks = wmObserved(reworked)
	}
	m.CostDenominator = m.AcceptedOutcomes
	human := 0.0
	humanKnown := r.Complete && len(r.TaskIDs) > 0 && len(r.Tasks) == len(r.TaskIDs)
	coveredTasks := map[string]bool{}
	coveredSessions := map[string]string{}
	var humanRefs []WorkMeasurementSource
	seenSessions := map[string]WorkMeasurementTranscript{}
	for _, t := range r.Transcripts {
		key := t.Provider + ":" + t.SessionID
		if t.Provider == "" || t.SessionID == "" {
			humanKnown = false
		}
		if prior, ok := seenSessions[key]; ok {
			if prior.Complete != t.Complete || prior.Attribution.State != t.Attribution.State || strings.Join(prior.TaskIDs, "\x00") != strings.Join(t.TaskIDs, "\x00") || !wmValueObserved(prior.HumanTurns) || !wmValueObserved(t.HumanTurns) || *prior.HumanTurns.Value != *t.HumanTurns.Value {
				humanKnown = false
			}
			continue
		}
		seenSessions[key] = t
		if t.Attribution.State != "linked" || len(t.TaskIDs) != 1 || !wmContains(r.TaskIDs, t.TaskIDs[0]) {
			humanKnown = false
			if len(t.Usage) > 0 {
				overlap = true
			}
			continue
		}
		records = append(records, wmScopeUsage(t.Usage, t.Provider+":"+t.SessionID)...)
		if t.ParentSessionID != "" {
			for _, u := range t.Usage {
				if u.Accounting != "child_exclusive" {
					overlap = true
				}
			}
		}
		if !t.Complete || t.HumanTurns.Value == nil || !wmValueObserved(t.HumanTurns) {
			humanKnown = false
		} else {
			coveredTasks[t.TaskIDs[0]] = true
			coveredSessions[key] = t.TaskIDs[0]
			human += *t.HumanTurns.Value
			humanRefs = append(humanRefs, t.HumanTurns.Sources...)
		}
	}
	for _, id := range r.TaskIDs {
		if !coveredTasks[id] {
			humanKnown = false
		}
	}
	for _, task := range r.Tasks {
		for _, attempt := range task.Attempts {
			if attempt.Provider == "" || attempt.SessionID == "" || coveredSessions[attempt.Provider+":"+attempt.SessionID] != task.TaskID {
				humanKnown = false
			}
		}
	}
	m.HumanTurns = wmUnknown("complete linked transcript coverage for every cohort task and managed session unavailable, or duplicate session observations conflict")
	if humanKnown {
		m.HumanTurns = wmObserved(human, humanRefs...)
	}
	m.Usage, m.Tokens, m.APIEquivalentUSD = wmUsageMetrics(records, p)
	if overlap {
		m.Tokens = wmUnknown("parent/child or multi-task usage overlap is unknown")
		m.APIEquivalentUSD = wmUnknown("usage overlap prevents a precise estimate")
		m.Diagnostics = append(m.Diagnostics, "Usage observations retained; overlapping totals are not added.")
	}
	if !r.Complete || m.AttemptsWithUsage < m.Attempts {
		m.APIEquivalentUSD = wmUnknown("cost coverage is incomplete")
		if m.Tokens.Value != nil {
			m.Tokens.Availability = "partial"
			m.Tokens.Reason = "observed tokens only; some attempts or sources missing"
		}
	}
	m.CostNumerator = m.APIEquivalentUSD
	if m.APIEquivalentUSD.Value != nil && m.AcceptedOutcomes.Value != nil && *m.AcceptedOutcomes.Value > 0 {
		m.CostPerAcceptedOutcome = wmObserved(*m.APIEquivalentUSD.Value / *m.AcceptedOutcomes.Value)
		m.CostPerAcceptedOutcome.Availability = "provisional"
		m.CostPerAcceptedOutcome.Reason = "API-equivalent estimate, not actual charges"
	}
	m.CalendarSeconds = wmMergeIntervals(calendars)
	m.ActiveSeconds = wmMergeIntervals(active)
	m.WaitingSeconds = wmMergeIntervals(waiting)
	for _, c := range r.Commands {
		if c.ProjectID != r.ProjectID || !wmContains(r.TaskIDs, c.TaskID) || len(c.Sources) == 0 || (c.Kind != "tusker" && c.Kind != "closeout") {
			continue
		}
		name := strings.TrimPrefix(strings.TrimPrefix(c.Intent, "rtk proxy "), "rtk ")
		obs := WorkMeasurementCommand{ID: c.Sources[0].File + ":" + c.ID, Name: name, Sources: c.Sources}
		if c.Outcome == "failure" || c.Outcome == "success" {
			failed := c.Outcome == "failure"
			obs.Failed = &failed
		}
		commands = append(commands, obs)
	}
	m.TuskerCommands, m.CommandFailures, m.CommandRetries, m.CommandDurationSeconds, m.CommandOutputBytes = wmCommandMetrics(commands)
	return m
}
func wmScopeUsage(us []WorkMeasurementUsage, scope string) []WorkMeasurementUsage {
	out := append([]WorkMeasurementUsage(nil), us...)
	for i := range out {
		out[i].Scope = scope + ":" + out[i].Scope
	}
	return out
}
func wmContains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func wmUsageMetrics(records []WorkMeasurementUsage, p *WorkMeasurementPrices) ([]WorkMeasurementUsageGroup, WorkMeasurementValue, WorkMeasurementValue) {
	groups := map[string][]WorkMeasurementUsage{}
	seen := map[string]string{}
	conflict := false
	for _, u := range records {
		b, _ := json.Marshal(u)
		identity := u.ID
		if identity == "" {
			identity = string(b)
		}
		if prior, ok := seen[identity]; ok {
			if prior != string(b) {
				conflict = true
			}
			continue
		}
		seen[identity] = string(b)
		key := u.Model + "\x00" + u.Effort
		groups[key] = append(groups[key], u)
	}
	keys := []string{}
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := []WorkMeasurementUsageGroup{}
	total := 0.0
	cost := 0.0
	known := len(records) > 0
	costKnown := p != nil && len(records) > 0
	var refs []WorkMeasurementSource
	for _, key := range keys {
		us := groups[key]
		g := WorkMeasurementUsageGroup{Model: us[0].Model, Effort: us[0].Effort}
		g.InputTokens = wmUsageField(us, func(u WorkMeasurementUsage) WorkMeasurementValue { return u.InputTokens })
		g.OutputTokens = wmUsageField(us, func(u WorkMeasurementUsage) WorkMeasurementValue { return u.OutputTokens })
		g.CachedInputTokens = wmUsageField(us, func(u WorkMeasurementUsage) WorkMeasurementValue { return u.CachedInputTokens })
		g.TotalTokens = wmUsageField(us, func(u WorkMeasurementUsage) WorkMeasurementValue { return u.TotalTokens })
		if g.TotalTokens.Value == nil {
			known = false
		} else {
			total += *g.TotalTokens.Value
		}
		refs = append(refs, g.TotalTokens.Sources...)
		if p != nil {
			rate, ok := p.Models[g.Model]
			if !ok || rate.InputUSDPerMillion == nil || rate.OutputUSDPerMillion == nil || rate.CachedInputUSDPerMillion == nil || g.InputTokens.Value == nil || g.OutputTokens.Value == nil || g.CachedInputTokens.Value == nil || *g.CachedInputTokens.Value > *g.InputTokens.Value {
				costKnown = false
			} else {
				cost += ((*g.InputTokens.Value-*g.CachedInputTokens.Value)**rate.InputUSDPerMillion + *g.CachedInputTokens.Value**rate.CachedInputUSDPerMillion + *g.OutputTokens.Value**rate.OutputUSDPerMillion) / 1e6
			}
		}
		out = append(out, g)
	}
	tokens := wmUnknown("no canonical usage coverage")
	estimate := wmUnknown("dated prices or cache/usage semantics unavailable")
	if known && !conflict {
		tokens = wmObserved(total, refs...)
	}
	if costKnown && !conflict {
		estimate = wmObserved(cost, refs...)
		estimate.Availability = "estimated"
		estimate.Reason = "API-equivalent USD using explicit snapshot " + p.Version + " dated " + p.Date
	}
	if conflict {
		tokens = wmUnknown("conflicting duplicate usage identity")
		estimate = wmUnknown("conflicting duplicate usage identity")
	}
	return out, tokens, estimate
}

// Cumulative counters are differentiated within a scope; a decrease starts a new counter epoch.
func wmUsageField(us []WorkMeasurementUsage, field func(WorkMeasurementUsage) WorkMeasurementValue) WorkMeasurementValue {
	sum := 0.0
	last := map[string]float64{}
	semantics := map[string]string{}
	var refs []WorkMeasurementSource
	for _, u := range us {
		v := field(u)
		if !wmValueObserved(v) {
			return wmUnknown("usage field missing or invalid")
		}
		n := *v.Value
		if prior := semantics[u.Scope]; prior != "" && prior != u.Semantics {
			return wmUnknown("mixed cumulative and delta observations require canonical identity")
		}
		semantics[u.Scope] = u.Semantics
		switch u.Semantics {
		case "delta":
			sum += n
		case "cumulative":
			prev := last[u.Scope]
			if n >= prev {
				sum += n - prev
			} else {
				sum += n
			}
			last[u.Scope] = n
		default:
			return wmUnknown("usage counter semantics unknown")
		}
		refs = append(refs, v.Sources...)
	}
	return wmObserved(sum, refs...)
}
func wmMergeIntervals(xs []WorkMeasurementInterval) WorkMeasurementValue {
	if len(xs) == 0 {
		return wmUnknown("no observed intervals")
	}
	type span struct{ s, e time.Time }
	ss := []span{}
	var refs []WorkMeasurementSource
	for _, x := range xs {
		s, ok := parseTuskerTime(x.Start)
		e, ok2 := parseTuskerTime(x.End)
		if !ok || !ok2 || e.Before(s) {
			return wmUnknown("missing timestamps or clock skew")
		}
		ss = append(ss, span{s, e})
		refs = append(refs, x.Sources...)
	}
	sort.Slice(ss, func(i, j int) bool { return ss[i].s.Before(ss[j].s) })
	start, end := ss[0].s, ss[0].e
	seconds := 0.0
	for _, s := range ss[1:] {
		if s.s.After(end) {
			seconds += end.Sub(start).Seconds()
			start, end = s.s, s.e
		} else if s.e.After(end) {
			end = s.e
		}
	}
	seconds += end.Sub(start).Seconds()
	return wmObserved(seconds, refs...)
}
func wmCommandMetrics(cs []WorkMeasurementCommand) (WorkMeasurementValue, WorkMeasurementValue, WorkMeasurementValue, WorkMeasurementValue, WorkMeasurementValue) {
	unknown := wmUnknown("command observations unavailable")
	if len(cs) == 0 {
		return unknown, unknown, unknown, unknown, unknown
	}
	count, failed, retries, duration, bytes := 0.0, 0.0, 0.0, 0.0, 0.0
	fk, rk, dk, bk := true, true, true, true
	seen := map[string]bool{}
	var refs []WorkMeasurementSource
	for _, c := range cs {
		if c.ID != "" && seen[c.ID] {
			continue
		}
		seen[c.ID] = true
		if !strings.HasPrefix(c.Name, "tusker ") && c.Name != "tusker" {
			continue
		}
		count++
		refs = append(refs, c.Sources...)
		if c.Failed == nil {
			fk = false
		} else if *c.Failed {
			failed++
		}
		if c.Retry == nil {
			rk = false
		} else if *c.Retry {
			retries++
		}
		if !wmValueObserved(c.DurationSeconds) {
			dk = false
		} else {
			duration += *c.DurationSeconds.Value
		}
		if !wmValueObserved(c.OutputBytes) {
			bk = false
		} else {
			bytes += *c.OutputBytes.Value
		}
	}
	f, r, d, b := unknown, unknown, unknown, unknown
	if fk {
		f = wmObserved(failed, refs...)
	}
	if rk {
		r = wmObserved(retries, refs...)
	}
	if dk {
		d = wmObserved(duration, refs...)
	}
	if bk {
		b = wmObserved(bytes, refs...)
	}
	return wmObserved(count, refs...), f, r, d, b
}

func wmValueObserved(v WorkMeasurementValue) bool {
	return v.Value != nil && (v.Availability == "observed" || v.Availability == "available") && *v.Value >= 0 && !math.IsNaN(*v.Value) && !math.IsInf(*v.Value, 0)
}
