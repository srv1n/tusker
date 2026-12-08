package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func workMeasurementRequest(t *testing.T, s *serveServer, path string) (int, serveWorkMeasurement) {
	t.Helper()
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	var out serveWorkMeasurement
	if w.Code == 200 {
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
	}
	return w.Code, out
}
func TestServeWorkMeasurementScopesBoundsAndMissing(t *testing.T) {
	s := newServeFixture(t)
	for _, path := range []string{"/api/work-measurement/APP-T-0001", "/api/work-measurement/APP-T-0001?project=app&path=/private/file", "/api/work-measurement/APP-T-0001?project=app&limit=51", "/api/work-measurement/APP-T-0001?project=app&offset=-1"} {
		code, _ := workMeasurementRequest(t, s, path)
		if code != 400 {
			t.Fatalf("%s = %d", path, code)
		}
	}
	code, out := workMeasurementRequest(t, s, "/api/work-measurement/APP-T-0001?project=app")
	if code != 200 || out.Measurement.Schema != WorkMeasurementSchema || out.Measurement.ProjectID != "app" || len(out.Measurement.Tasks) != 1 {
		t.Fatalf("code=%d report=%+v", code, out)
	}
	if len(out.Measurement.Tasks[0].Attempts) != 0 || out.Measurement.Complete || out.Metrics.Tokens.Value != nil {
		t.Fatalf("missing run became complete/measured: %+v", out)
	}
	code, _ = workMeasurementRequest(t, s, "/api/work-measurement/APP-T-0001?project=other")
	if code != 404 {
		t.Fatalf("cross project=%d", code)
	}
	code, _ = workMeasurementRequest(t, s, "/api/work-measurement/MISSING?project=app")
	if code != 404 {
		t.Fatalf("missing task=%d", code)
	}
	w := httptest.NewRecorder()
	s.handleWorkMeasurement(w, httptest.NewRequest(http.MethodPost, "/?project=app", nil), "APP-T-0001")
	if w.Code != 405 {
		t.Fatalf("write allowed: %d", w.Code)
	}
}
func TestServeWorkMeasurementAttemptPaginationAndReadOnly(t *testing.T) {
	s := newServeFixture(t)
	// The same task identity in another project must never leak into this report.
	if err := s.store.SaveAttempt(RunAttempt{AttemptID: "foreign", ProjectID: "other", RecordID: "APP-T-0007", ItemID: "APP-T-0007", Outcome: "succeeded"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := s.store.SaveAttempt(RunAttempt{AttemptID: fmt.Sprintf("attempt-%d", i), ProjectID: "app", RecordID: "APP-T-0007", ItemID: "APP-T-0007", Outcome: "failed", StartedAt: "2026-11-06T00:00:00Z"}); err != nil {
			t.Fatal(err)
		}
	}
	source := filepath.Join(s.store.stateRoot, "measurement-read-only-sentinel")
	if err := os.WriteFile(source, []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := s.store.ListAttemptsForRun("app", "APP-T-0007")
	if err != nil {
		t.Fatal(err)
	}
	code, out := workMeasurementRequest(t, s, "/api/work-measurement/APP-T-0007?project=app&limit=1&offset=1")
	if code != 200 || out.CollectedAttempts != 3 || len(out.Measurement.Tasks[0].Attempts) != 1 {
		t.Fatalf("pagination=%d %+v", code, out)
	}
	attempt := out.Measurement.Tasks[0].Attempts[0]
	if attempt.AttemptID != "attempt-1" || attempt.Configuration.Availability == "available" || attempt.FinishedAt != "" {
		t.Fatalf("incomplete attempt became complete: %+v", attempt)
	}
	after, err := s.store.ListAttemptsForRun("app", "APP-T-0007")
	if err != nil || len(after) != len(before) {
		t.Fatalf("attempts changed: %v", err)
	}
	content, err := os.ReadFile(source)
	if err != nil || string(content) != "unchanged" {
		t.Fatal("source mutated")
	}
}

func TestServeWorkMeasurementUsesPersistedTaskEvidence(t *testing.T) {
	s := newServeFixture(t)
	path := filepath.Join(s.vaultPath, "work", "tasks", "APP-T-0001.md")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Replace(string(raw), "status: \"review\"", "status: \"closed\"\naccepted_by: \"human:owner\"\naccepted_at: \"2026-11-06T00:00:00Z\"", 1)
	body = strings.Replace(body, "go test ./cmd/tusker -run TestServe -count=1 | pending", "command: go test ./cmd/tusker -run TestServe -count=1 | pass", 1)
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	code, out := workMeasurementRequest(t, s, "/api/work-measurement/APP-T-0001?project=app")
	if code != 200 {
		t.Fatalf("status=%d", code)
	}
	task := out.Measurement.Tasks[0]
	if task.ReviewAccepted == nil || !*task.ReviewAccepted || task.CommandChecks == nil || !*task.CommandChecks {
		t.Fatalf("persisted evidence missing: %+v", task)
	}
	if out.Metrics.AcceptedOutcomes.Value == nil || *out.Metrics.AcceptedOutcomes.Value != 1 || out.Metrics.CommandCheckedTasks.Value == nil || *out.Metrics.CommandCheckedTasks.Value != 1 {
		t.Fatalf("CLI/UI evidence semantics disagree: %+v", out.Metrics)
	}
}

func TestServeWorkMeasurementCalendarBounds(t *testing.T) {
	slowTest(t)
	for _, tc := range []struct {
		name, status, created, closed string
		known                         bool
	}{
		{"closed", "closed", "2026-11-06T00:00:00Z", "2026-11-06T02:00:00Z", true},
		{"open ignores stale close", "review", "2026-11-06T00:00:00Z", "2026-11-06T02:00:00Z", false},
		{"missing creation", "closed", "", "2026-11-06T02:00:00Z", false},
		{"missing closure", "closed", "2026-11-06T00:00:00Z", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newServeFixture(t)
			path := filepath.Join(s.vaultPath, "work", "tasks", "APP-T-0001.md")
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			body := strings.Replace(string(raw), "status: \"review\"", "status: \""+tc.status+"\"", 1)
			body = regexp.MustCompile(`(?m)^created_at:.*$`).ReplaceAllString(body, "created_at: \""+tc.created+"\"")
			body = strings.Replace(body, "---\n", "---\nclosed_at: \""+tc.closed+"\"\n", 1)
			if err := os.WriteFile(path, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			code, out := workMeasurementRequest(t, s, "/api/work-measurement/APP-T-0001?project=app")
			if code != 200 {
				t.Fatalf("status=%d", code)
			}
			calendar := out.Metrics.CalendarSeconds
			if tc.known {
				if calendar.Value == nil || *calendar.Value != 7200 || calendar.Availability != "observed" {
					t.Fatalf("known calendar bounds lost: %+v", calendar)
				}
				if len(calendar.Sources) != 1 || calendar.Sources[0].ProjectID != "app" || calendar.Sources[0].TaskID != "APP-T-0001" || calendar.Sources[0].File != path {
					t.Fatalf("calendar provenance lost: %+v", calendar.Sources)
				}
			} else if calendar.Value != nil || calendar.Availability != "unknown" {
				t.Fatalf("missing/open bounds became known: %+v", calendar)
			}
			if tc.status == "review" && out.Measurement.Tasks[0].ClosedAt != "" {
				t.Fatal("open task retained stale closure time")
			}
		})
	}
}
