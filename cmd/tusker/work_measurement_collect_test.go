package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func workMeasurementFixture(t *testing.T) (string, *RuntimeStore) {
	t.Helper()
	root := t.TempDir()
	store, err := OpenRuntimeStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	for _, project := range []string{"selected", "other"} {
		if err := store.UpsertRun(RunStatus{ProjectID: project, RecordID: "APP-T-0001", ItemID: "APP-T-0001", ActiveAttemptID: project + "-3", Runner: "codex", RunnerModel: "current-model", AttemptOutcome: "success"}); err != nil {
			t.Fatal(err)
		}
		for i, outcome := range []string{"failed", "failed", "success", "running", "cancelled"} {
			id := project + "-" + string(rune('1'+i))
			finished := "2026-01-01T01:00:00Z"
			if outcome == "running" {
				finished = ""
			}
			if err := store.SaveAttempt(RunAttempt{AttemptID: id, ProjectID: project, RecordID: "APP-T-0001", ItemID: "APP-T-0001", Runner: "codex", SessionRef: id + "-session", Outcome: outcome, StartedAt: "2026-01-01T00:00:00Z", FinishedAt: finished, RawLogPath: filepath.Join(root, "pruned-"+id)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, turn := range []RunTurn{
		{AttemptID: "selected-3", ProjectID: "selected", RecordID: "APP-T-0001", TurnID: "observed", InputTokens: 0, OutputTokens: 5, TotalTokens: 5},
		{AttemptID: "selected-4", ProjectID: "selected", RecordID: "APP-T-0001", TurnID: "unknown"},
	} {
		if err := store.SaveTurn(turn); err != nil {
			t.Fatal(err)
		}
	}
	return root, store
}

func workMeasurementFingerprint(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			b, e := os.ReadFile(path)
			if e != nil {
				return e
			}
			out[path] = workMeasurementRecordIdentity(struct {
				Mode  os.FileMode
				Bytes []byte
			}{info.Mode(), b})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestWorkMeasurementCollectAllAttemptsAndIsolation(t *testing.T) {
	root, store := workMeasurementFixture(t)
	// Close the writer so the fingerprint proves persistent content is unchanged.
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	before := workMeasurementFingerprint(t, root)
	opts := WorkMeasurementCollectOptions{StateRoot: root, ProjectID: "selected", TaskIDs: []string{"APP-T-0001", "APP-T-0001"}, CapturedAt: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)}
	got, err := CollectWorkMeasurement(opts)
	if err != nil {
		t.Fatal(err)
	}
	again, err := CollectWorkMeasurement(opts)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, again) {
		t.Fatal("same selected evidence changed output")
	}
	if got.Schema != WorkMeasurementSchema || len(got.Tasks) != 1 || len(got.Tasks[0].Attempts) != 5 {
		t.Fatalf("missing attempts: %+v", got)
	}
	for _, a := range got.Tasks[0].Attempts {
		if !strings.HasPrefix(a.AttemptID, "selected-") {
			t.Fatalf("cross-project attempt: %s", a.AttemptID)
		}
	}
	if got.Tasks[0].State != "unknown" {
		t.Fatal("run outcome invented tracker state")
	}
	if got.Tasks[0].Attempts[0].Model != "" {
		t.Fatal("current model leaked to historical attempt")
	}
	observed := got.Tasks[0].Attempts[2].Usage[0].OutputTokens
	absent := got.Tasks[0].Attempts[3].Usage[0].InputTokens
	if observed.Value == nil || *observed.Value != 5 || absent.Value != nil {
		t.Fatal("observed usage and unknown usage collapsed")
	}
	zero := 0.0
	got.Tasks[0].Attempts[2].Usage[0].InputTokens = WorkMeasurementValue{Value: &zero, Availability: "available", Sources: got.Tasks[0].Attempts[2].Usage[0].Sources}
	wire, _ := json.Marshal(got)
	if !strings.Contains(string(wire), `"value":null`) || !strings.Contains(string(wire), `"value":0`) {
		t.Fatal("nullable contract lost")
	}
	if !reflect.DeepEqual(before, workMeasurementFingerprint(t, root)) {
		t.Fatal("collection mutated runtime files")
	}
	if got.Complete {
		t.Fatal("pruned artifacts reported complete")
	}
}

func TestWorkMeasurementCollectMissingAndSymlinkSidecar(t *testing.T) {
	root := filepath.Join(t.TempDir(), "absent")
	got, err := CollectWorkMeasurement(WorkMeasurementCollectOptions{StateRoot: root, ProjectID: "p", TaskIDs: []string{"T"}})
	if err != nil || got.Complete || len(got.Tasks) != 1 || len(got.Diagnostics) == 0 {
		t.Fatalf("missing DB not diagnostic: %+v %v", got, err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("collector created missing runtime root")
	}
	state, store := workMeasurementFixture(t)
	store.Close()
	target := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(target, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	sidecar := filepath.Join(state, "daemon.db-wal")
	os.Remove(sidecar)
	if err := os.Symlink(target, sidecar); err != nil {
		t.Fatal(err)
	}
	before := workMeasurementFingerprint(t, state)
	got, err = CollectWorkMeasurement(WorkMeasurementCollectOptions{StateRoot: state, ProjectID: "selected", TaskIDs: []string{"APP-T-0001"}})
	if err != nil || got.Complete || len(got.Diagnostics) == 0 {
		t.Fatal("symlink sidecar was not refused")
	}
	if !reflect.DeepEqual(before, workMeasurementFingerprint(t, state)) {
		t.Fatal("refusal changed files")
	}
	b, _ := os.ReadFile(target)
	if string(b) != "secret" {
		t.Fatal("sidecar target changed")
	}
}

func TestWorkMeasurementCollectBoundsAndChangingSnapshot(t *testing.T) {
	root, store := workMeasurementFixture(t)
	got, err := CollectWorkMeasurement(WorkMeasurementCollectOptions{StateRoot: root, ProjectID: "selected", TaskIDs: []string{"APP-T-0001", "APP-T-0002"}, MaxTasks: 1, MaxAttemptsPerTask: 2})
	if err != nil || got.Complete || len(got.Tasks) != 1 || len(got.Tasks[0].Attempts) != 2 || !strings.Contains(strings.Join(got.Diagnostics, ","), "task_bound_reached") {
		t.Fatalf("bounds hidden: %+v %v", got, err)
	}
	got, err = CollectWorkMeasurement(WorkMeasurementCollectOptions{StateRoot: root, ProjectID: "selected", TaskIDs: []string{"APP-T-0001"}, afterRead: func() {
		if err := store.SetSetting("measurement-change", "changed"); err != nil {
			t.Fatal(err)
		}
	}})
	if err != nil || !strings.Contains(strings.Join(got.Diagnostics, ","), "runtime_changed_during_collection") {
		t.Fatalf("changing source hidden: %+v %v", got, err)
	}
}

func TestWorkMeasurementCollectUnsupportedSchema(t *testing.T) {
	root := t.TempDir()
	store, err := OpenRuntimeStore(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.exec("ALTER TABLE runs RENAME COLUMN runner_model TO removed_model"); err != nil {
		t.Fatal(err)
	}
	store.Close()
	before := workMeasurementFingerprint(t, root)
	got, err := CollectWorkMeasurement(WorkMeasurementCollectOptions{StateRoot: root, ProjectID: "p", TaskIDs: []string{"T"}})
	if err != nil || got.Complete || !strings.Contains(strings.Join(got.Tasks[0].Diagnostics, ","), "schema_unsupported") {
		t.Fatalf("unsupported schema hidden: %+v %v", got, err)
	}
	if !reflect.DeepEqual(before, workMeasurementFingerprint(t, root)) {
		t.Fatal("unsupported schema was modified")
	}
}

func TestWorkMeasurementCollectArtifactIdentityAndBounds(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "artifact")
	if err := os.WriteFile(path, []byte("private content"), 0600); err != nil {
		t.Fatal(err)
	}
	source := WorkMeasurementSource{File: path}
	budget := int64(100)
	got := workMeasurementArtifactIdentity(source, &budget)
	if got.Availability != "available" || got.ContentID != "sha256:1eb1e277f99fe7cc799941c72fa82ffbfcd7ce4e7c795ca1d02172c3ad4bbd73" || budget != 85 {
		t.Fatalf("identity missing: %+v budget=%d", got, budget)
	}
	budget = 2
	got = workMeasurementArtifactIdentity(source, &budget)
	if got.Availability != "partial" || got.Reason != "artifact_byte_bound_reached" {
		t.Fatal("artifact bound hidden")
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	budget = 100
	got = workMeasurementArtifactIdentity(WorkMeasurementSource{File: link}, &budget)
	if got.Availability != "unavailable" {
		t.Fatal("artifact symlink followed")
	}
}

func TestWorkMeasurementCollectArtifactChangingAfterRead(t *testing.T) {
	root, store := workMeasurementFixture(t)
	path := filepath.Join(root, "available-artifact")
	if err := os.WriteFile(path, []byte("initial"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.exec("UPDATE attempts SET raw_log_path = ? WHERE attempt_id = ?", path, "selected-3"); err != nil {
		t.Fatal(err)
	}
	got, err := CollectWorkMeasurement(WorkMeasurementCollectOptions{StateRoot: root, ProjectID: "selected", TaskIDs: []string{"APP-T-0001"}, afterRead: func() {
		if err := os.WriteFile(path, []byte("changed content"), 0600); err != nil {
			t.Fatal(err)
		}
	}})
	if err != nil || !strings.Contains(strings.Join(got.Diagnostics, ","), "artifact_changed_during_collection") {
		t.Fatalf("changing artifact hidden: %+v %v", got, err)
	}
	sources := got.Tasks[0].Attempts[2].Sources
	if sources[len(sources)-1].Availability != "partial" {
		t.Fatal("changed source retained complete availability")
	}
}
