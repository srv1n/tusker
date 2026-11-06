package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// CollectWorkMeasurement reads only explicit identities and never reconciles or
// migrates runtime state. Diagnostics are usable results, not empty successes.
func CollectWorkMeasurement(o WorkMeasurementCollectOptions) (WorkMeasurement, error) {
	if strings.TrimSpace(o.ProjectID) == "" || len(o.TaskIDs) == 0 {
		return WorkMeasurement{}, fmt.Errorf("measurement requires project and explicit task IDs")
	}
	if o.CapturedAt.IsZero() {
		o.CapturedAt = time.Now().UTC()
	}
	if o.MaxTasks <= 0 || o.MaxTasks > 100 {
		o.MaxTasks = 100
	}
	if o.MaxAttemptsPerTask <= 0 || o.MaxAttemptsPerTask > 10000 {
		o.MaxAttemptsPerTask = 10000
	}
	if o.MaxTurnsPerAttempt <= 0 || o.MaxTurnsPerAttempt > 10000 {
		o.MaxTurnsPerAttempt = 10000
	}
	ids := make([]string, 0, len(o.TaskIDs))
	seen := map[string]bool{}
	for _, id := range o.TaskIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			return WorkMeasurement{}, fmt.Errorf("empty task identity")
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	m := WorkMeasurement{Schema: WorkMeasurementSchema, CollectorVersion: WorkMeasurementCollectorVersion, CapturedAt: o.CapturedAt, ProjectID: o.ProjectID, CohortID: o.CohortID, TaskIDs: append([]string{}, ids...), Tasks: []WorkMeasurementTask{}, Complete: true, Diagnostics: []string{}}
	if len(ids) > o.MaxTasks {
		ids = ids[:o.MaxTasks]
		m.Complete = false
		m.Diagnostics = append(m.Diagnostics, "task_bound_reached")
	}
	for _, id := range ids {
		state := o.TaskStates[id]
		if state == "" {
			state = "unknown"
		}
		m.Tasks = append(m.Tasks, WorkMeasurementTask{TaskID: id, State: state, Attempts: []WorkMeasurementAttempt{}, Sources: []WorkMeasurementSource{}, Diagnostics: []string{}})
	}
	before := workMeasurementRuntimeIdentity(o.StateRoot)
	store, cleanupSnapshot, err := openWorkMeasurementSnapshot(o.StateRoot)
	if err != nil {
		m.Complete = false
		code := "runtime_unavailable"
		if strings.Contains(err.Error(), "runtime_snapshot_byte_bound_reached") {
			code = "runtime_snapshot_byte_bound_reached"
		}
		if strings.Contains(err.Error(), "runtime_snapshot_source_changed") {
			code = "runtime_snapshot_source_changed"
		}
		if errors.Is(err, os.ErrNotExist) {
			code = "runtime_missing"
		}
		m.Diagnostics = append(m.Diagnostics, code)
		return m, nil
	}
	defer cleanupSnapshot()
	var versionBefore, versionAfter int
	if err = store.queryRowScan("PRAGMA data_version", nil, &versionBefore); err != nil {
		m.Complete = false
		m.Diagnostics = append(m.Diagnostics, "runtime_snapshot_unavailable")
		return m, nil
	}
	budget := int64(256 << 20)
	artifactSnapshots := map[string]os.FileInfo{}
	for i := range m.Tasks {
		task := &m.Tasks[i]
		rows, queryErr := store.query("SELECT "+runtimeRunColumns+" FROM runs WHERE project_id = ? AND record_id = ? LIMIT 1", o.ProjectID, task.TaskID)
		if queryErr != nil {
			task.Diagnostics = append(task.Diagnostics, "runtime_schema_unsupported_or_unreadable")
			m.Complete = false
			continue
		}
		runs, queryErr := scanRunRows(rows, 1)
		rows.Close()
		if queryErr != nil {
			task.Diagnostics = append(task.Diagnostics, "runtime_schema_unsupported_or_unreadable")
			m.Complete = false
			continue
		}
		var run RunStatus
		if len(runs) > 0 {
			run = runs[0]
			task.Sources = append(task.Sources, WorkMeasurementSource{ProjectID: o.ProjectID, TaskID: task.TaskID, File: runtimeStoreDBPath(o.StateRoot), EventID: "run:" + task.TaskID, ContentID: workMeasurementRecordIdentity(run), Availability: "available"})
		}
		attempts, truncated, readErr := store.ListAttemptsForRunPage(o.ProjectID, task.TaskID, o.MaxAttemptsPerTask)
		if readErr != nil {
			task.Diagnostics = append(task.Diagnostics, "attempts_unavailable")
			m.Complete = false
			continue
		}
		if truncated {
			task.Diagnostics = append(task.Diagnostics, "attempt_bound_reached")
			m.Complete = false
		}
		if len(attempts) == 0 {
			task.Diagnostics = append(task.Diagnostics, "attempts_missing")
			m.Complete = false
		}
		sort.Slice(attempts, func(i, j int) bool { return attempts[i].AttemptID < attempts[j].AttemptID })
		for _, a := range attempts {
			src := WorkMeasurementSource{ProjectID: o.ProjectID, TaskID: task.TaskID, AttemptID: a.AttemptID, File: runtimeStoreDBPath(o.StateRoot), EventID: "attempt:" + a.AttemptID, Availability: "available", ContentID: workMeasurementRecordIdentity(a)}
			out := WorkMeasurementAttempt{AttemptID: a.AttemptID, ParentAttemptID: a.ParentAttemptID, Outcome: a.Outcome, Provider: a.Runner, SessionID: a.SessionRef, StartedAt: a.StartedAt, FinishedAt: a.FinishedAt, Attribution: WorkMeasurementAttribution{State: "linked", Basis: "explicit_managed_identity", Confidence: "high"}, Sources: []WorkMeasurementSource{src}, Usage: []WorkMeasurementUsage{}, Diagnostics: []string{}}
			if out.Outcome == "" {
				out.Outcome = "unknown"
			}
			// A run's current model is not evidence for an older attempt.
			if run.ActiveAttemptID == a.AttemptID {
				out.Model = run.RunnerModel
				out.Effort = run.RunnerEffort
			}
			out.Configuration = src
			out.Configuration.EventID = "attempt_configuration:" + a.AttemptID
			out.Configuration.Availability = "partial"
			out.Configuration.Reason = "effective_configuration_not_captured"
			for _, path := range []string{a.PromptPath, a.EventSinkPath, a.RawLogPath, a.StatusPath} {
				if path == "" {
					continue
				}
				evidence := src
				evidence.File = path
				evidence.EventID = ""
				evidence.ContentID = ""
				evidence = workMeasurementArtifactIdentity(evidence, &budget)
				if evidence.Availability == "available" {
					if info, statErr := os.Lstat(path); statErr == nil {
						artifactSnapshots[path] = info
					}
				}
				if evidence.Availability != "available" {
					m.Complete = false
				}
				out.Sources = append(out.Sources, evidence)
			}
			if a.PromptPath == "" && a.EventSinkPath == "" && a.RawLogPath == "" && a.StatusPath == "" {
				out.Diagnostics = append(out.Diagnostics, "artifact_references_missing")
				m.Complete = false
			}
			turns, turnBound, turnErr := store.ListTurnsForAttemptPage(a.AttemptID, o.MaxTurnsPerAttempt)
			if turnErr != nil {
				out.Diagnostics = append(out.Diagnostics, "turns_unavailable")
				m.Complete = false
			}
			if turnBound {
				out.Diagnostics = append(out.Diagnostics, "turn_bound_reached")
				m.Complete = false
			}
			for _, t := range turns {
				if t.ProjectID != o.ProjectID || t.RecordID != task.TaskID {
					out.Diagnostics = append(out.Diagnostics, "turn_identity_mismatch")
					m.Complete = false
					continue
				}
				ts := src
				ts.EventID = ""
				ts.TurnID = t.TurnID
				ts.ContentID = workMeasurementRecordIdentity(t)
				// Presence is captured per field. Legacy positive counters remain
				// observations; legacy/default zeros remain missing.
				value := func(n int, source string) WorkMeasurementValue {
					v := WorkMeasurementValue{Availability: "missing", Reason: "zero_default_has_no_usage_observation", Sources: []WorkMeasurementSource{ts}}
					source = normalizeTokenUsageSource(n, source)
					if source != "" {
						x := float64(n)
						v.Value = &x
						v.Availability = "available"
						v.Reason = ""
						if source == tokenUsageDerived {
							v.Reason = "derived_sum_of_input_and_output_tokens"
						}
					}
					return v
				}
				out.Usage = append(out.Usage, WorkMeasurementUsage{ID: a.AttemptID + ":" + t.TurnID, Scope: "turn", Semantics: "delta", Accounting: "unknown", Model: out.Model, Effort: out.Effort, InputTokens: value(t.InputTokens, t.InputTokensSource), OutputTokens: value(t.OutputTokens, t.OutputTokensSource), TotalTokens: value(t.TotalTokens, t.TotalTokensSource), CachedInputTokens: WorkMeasurementValue{Availability: "missing", Reason: "not_captured", Sources: []WorkMeasurementSource{ts}}, Sources: []WorkMeasurementSource{ts}})
			}
			if len(out.Usage) == 0 {
				out.Diagnostics = append(out.Diagnostics, "usage_missing")
			}
			task.Attempts = append(task.Attempts, out)
		}
	}
	if o.afterRead != nil {
		o.afterRead()
	}
	for ti := range m.Tasks {
		for ai := range m.Tasks[ti].Attempts {
			for si := range m.Tasks[ti].Attempts[ai].Sources {
				src := &m.Tasks[ti].Attempts[ai].Sources[si]
				snapshot, ok := artifactSnapshots[src.File]
				if !ok {
					continue
				}
				current, statErr := os.Lstat(src.File)
				if statErr != nil || !os.SameFile(snapshot, current) || snapshot.Size() != current.Size() || !snapshot.ModTime().Equal(current.ModTime()) {
					src.Availability = "partial"
					src.Reason = "artifact_changed_during_collection"
					m.Complete = false
					m.Diagnostics = append(m.Diagnostics, "artifact_changed_during_collection")
				}
			}
		}
	}
	err = store.queryRowScan("PRAGMA data_version", nil, &versionAfter)
	if err != nil || versionBefore != versionAfter || before != workMeasurementRuntimeIdentity(o.StateRoot) {
		m.Complete = false
		m.Diagnostics = append(m.Diagnostics, "runtime_changed_during_collection")
	}
	return m, nil
}

func workMeasurementRecordIdentity(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Metadata includes sidecars and excludes access times. data_version also
// detects committed changes whose file size and timestamps happen to match.
func workMeasurementRuntimeIdentity(root string) string {
	var parts []string
	for _, name := range []string{"daemon.db", "daemon.db-wal", "daemon.db-shm"} {
		p := filepath.Join(root, name)
		info, err := os.Lstat(p)
		if err != nil {
			parts = append(parts, name+":missing")
			continue
		}
		parts = append(parts, fmt.Sprintf("%s:%d:%d:%s", name, info.Size(), info.ModTime().UnixNano(), info.Mode()))
	}
	return strings.Join(parts, "|")
}

func workMeasurementArtifactIdentity(s WorkMeasurementSource, budget *int64) WorkMeasurementSource {
	info, err := os.Lstat(s.File)
	if err != nil {
		s.Availability = "missing"
		s.Reason = "artifact_unavailable"
		return s
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		s.Availability = "unavailable"
		s.Reason = "artifact_not_regular"
		return s
	}
	limit := int64(64 << 20)
	if *budget < limit {
		limit = *budget
	}
	if info.Size() > limit {
		s.Availability = "partial"
		s.Reason = "artifact_byte_bound_reached"
		return s
	}
	f, err := os.Open(s.File)
	if err != nil {
		s.Availability = "missing"
		s.Reason = "artifact_unavailable"
		return s
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		s.Availability = "partial"
		s.Reason = "artifact_changed_during_collection"
		return s
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, limit+1))
	*budget -= n
	after, statErr := os.Lstat(s.File)
	if err != nil || statErr != nil || n > limit || !os.SameFile(info, after) || info.Size() != after.Size() || !info.ModTime().Equal(after.ModTime()) {
		s.Availability = "partial"
		s.Reason = "artifact_changed_during_collection"
		return s
	}
	s.ContentID = "sha256:" + hex.EncodeToString(h.Sum(nil))
	s.Availability = "available"
	return s
}
