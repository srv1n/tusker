package main

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (s *serveServer) handleWorkMeasurement(w http.ResponseWriter, r *http.Request, taskID string) {
	if r.Method != http.MethodGet {
		serveJSON(w, 405, map[string]any{"error": "read-only endpoint"})
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project"))
	if projectID == "" || taskID == "" || strings.ContainsAny(taskID, "/\\") {
		serveJSON(w, 400, map[string]any{"error": "explicit project and single task required"})
		return
	}
	for key := range r.URL.Query() {
		if key != "project" && key != "offset" && key != "limit" {
			serveJSON(w, 400, map[string]any{"error": "unsupported measurement selector"})
			return
		}
	}
	offset, limit := 0, 25
	for key, target := range map[string]*int{"offset": &offset, "limit": &limit} {
		if raw := r.URL.Query().Get(key); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 0 {
				serveJSON(w, 400, map[string]any{"error": "invalid pagination"})
				return
			}
			*target = n
		}
	}
	if limit < 1 || limit > 50 || offset > 200 {
		serveJSON(w, 400, map[string]any{"error": "pagination exceeds bounds"})
		return
	}
	// Do not use loadSnapshotForRequest: it signals operator activity to the daemon.
	snap, err := s.loadSnapshotForProject(projectID)
	if err != nil {
		serveJSON(w, 404, map[string]any{"error": err.Error()})
		return
	}
	task, ok := snap.notesByID[taskID]
	if !ok || serveNoteKind(task) != "task" || snap.projectID != projectID {
		serveJSON(w, 404, map[string]any{"error": "task not found in project"})
		return
	}
	stateRoot := DefaultStateRoot()
	if s.store != nil {
		stateRoot = s.store.stateRoot
	}
	now := time.Now().UTC()
	if s.now != nil {
		now = s.now()
	}
	report, err := CollectWorkMeasurement(WorkMeasurementCollectOptions{StateRoot: stateRoot, ProjectID: projectID, TaskIDs: []string{taskID}, TaskStates: map[string]string{taskID: serveTaskStatus(snap, task)}, CapturedAt: now, MaxTasks: 1, MaxAttemptsPerTask: 200, MaxTurnsPerAttempt: 100})
	if err != nil {
		serveJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	if len(report.Tasks) == 1 {
		enrichWorkMeasurementTask(&report.Tasks[0], task, projectID)
	}
	metrics := BuildWorkMeasurementMetrics(report, nil)
	total := 0
	if len(report.Tasks) > 0 {
		total = len(report.Tasks[0].Attempts)
		start := offset
		if start > total {
			start = total
		}
		end := start + limit
		if end > total {
			end = total
		}
		report.Tasks[0].Attempts = report.Tasks[0].Attempts[start:end]
	}
	corrections := []serveFeedbackDoc{}
	records, feedbackErr := feedbackRecordsForVault(snap.project.VaultRoot, snap.project.RepoRoot, time.Time{})
	if feedbackErr != nil {
		report.Complete = false
		report.Diagnostics = append(report.Diagnostics, "corrections_unavailable")
	} else {
		for _, record := range records {
			doc := serveFeedbackDocFromRecord(record)
			related := doc.Context == taskID
			for _, id := range doc.Related {
				if wikiTarget(id) == taskID {
					related = true
				}
			}
			if !related {
				continue
			}
			if len(corrections) == 50 {
				report.Complete = false
				report.Diagnostics = append(report.Diagnostics, "correction_bound_reached")
				break
			}
			corrections = append(corrections, doc)
		}
	}
	cards := serveEvidenceCards(snap, task)
	if len(cards) > 100 {
		cards = cards[:100]
		report.Complete = false
		report.Diagnostics = append(report.Diagnostics, "evidence_bound_reached")
	}
	checks := serveVerificationRows(task)
	if len(checks) > 100 {
		checks = checks[:100]
		report.Complete = false
		report.Diagnostics = append(report.Diagnostics, "verification_bound_reached")
	}
	serveJSON(w, 200, serveWorkMeasurement{Measurement: report, Metrics: metrics, Offset: offset, Limit: limit, CollectedAttempts: total, Evidence: cards, Corrections: corrections, Verification: checks})
}
