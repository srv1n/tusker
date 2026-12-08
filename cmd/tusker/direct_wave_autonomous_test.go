package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func autonomousWaveFixture(t *testing.T, members []string, extra map[string]any) (vault string, store *RuntimeStore, project RegisteredProject) {
	t.Helper()
	vault, store, project = authorityFixture(t)
	writeDirectWave(t, vault, "W-0001", members, extra)
	return vault, store, project
}

func queuedDirectives(t *testing.T, store *RuntimeStore, projectID string) []RunDirective {
	t.Helper()
	directives, err := store.ListActiveRunDirectives(projectID, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	return directives
}

func TestDirectWaveAutonomousStartHonorsConcurrency(t *testing.T) {
	slowTest(t)
	vault, store, project := autonomousWaveFixture(t, []string{"APP-T-0001", "APP-T-0002"}, map[string]any{"concurrency": 1})
	writeDirectTask(t, vault, "APP-T-0001", "W-0001", nil)
	writeDirectTask(t, vault, "APP-T-0002", "W-0001", nil)
	result, err := directWaveStart(vault, store, "W-0001", "human:sarav")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.QueuedTaskIDs) != 1 {
		t.Fatalf("start queued beyond concurrency=1: %v", result.QueuedTaskIDs)
	}
	if got, err := queueAuthorizedWaveFrontier(vault, store, project.ProjectID, "W-0001", time.Now().UTC()); err != nil || len(got) != 0 {
		t.Fatalf("re-poll oversubscribed the wave: %v err=%v", got, err)
	}
}

func TestDirectWaveAutonomousPollOnceQueuesAuthorizedFrontier(t *testing.T) {
	slowTest(t)
	vault, store, project := autonomousWaveFixture(t, []string{"APP-T-0001", "APP-T-0002"}, nil)
	writeDirectTask(t, vault, "APP-T-0001", "W-0001", nil)
	writeDirectTask(t, vault, "APP-T-0002", "W-0001", map[string]any{"dependencies": []any{"APP-T-0001:hard"}})
	directWaveStartInjectCrashBeforeQueue = func() bool { return true }
	result, err := directWaveStart(vault, store, "W-0001", "human:sarav")
	directWaveStartInjectCrashBeforeQueue = nil
	if err != nil {
		t.Fatal(err)
	}
	if result.Authorization != "authorized" || result.State != "Waiting" || len(result.QueuedTaskIDs) != 0 {
		t.Fatalf("crashed start did not leave durable armed Waiting: %#v", result)
	}
	if err := store.SetProjectEnabled(project.ProjectID, true); err != nil {
		t.Fatal(err)
	}
	daemon, err := NewDaemon(DefaultStateRoot())
	if err != nil {
		t.Fatal(err)
	}
	defer daemon.Close()
	daemon.dispatchRefusalReason = oneShotDispatchRefusal("tusker daemon run --once")
	pollErr := daemon.PollOnce(context.Background())
	if pollErr != nil && !strings.Contains(pollErr.Error(), "cannot dispatch local runners") {
		t.Fatalf("one-shot poll returned an unexpected error: %v", pollErr)
	}
	directives := queuedDirectives(t, store, project.ProjectID)
	if len(directives) != 1 || directives[0].RecordID != "APP-T-0001" || directives[0].WaveID != "W-0001" {
		t.Fatalf("poll did not queue exactly the authorized root: %#v", directives)
	}
	idx, err := loadV7Index(vault)
	if err != nil {
		t.Fatal(err)
	}
	wave := idx.Waves["W-0001"]
	if directives[0].AuthorizationFingerprint != stringField(wave.Data, "authorization_fingerprint") || directives[0].WaveAuthorizedAt != stringField(wave.Data, "authorized_at") {
		t.Fatalf("poll-queued directive is not bound to exact wave authority: %#v", directives[0])
	}
}

func TestDirectWaveAutonomousResumeRefusesStaleMaterial(t *testing.T) {
	slowTest(t)
	vault, store, project := autonomousWaveFixture(t, []string{"APP-T-0001", "APP-T-0002"}, nil)
	writeDirectTask(t, vault, "APP-T-0001", "W-0001", nil)
	writeDirectTask(t, vault, "APP-T-0002", "W-0001", map[string]any{"dependencies": []any{"APP-T-0001:hard"}})
	if _, err := directWaveStart(vault, store, "W-0001", "human:sarav"); err != nil {
		t.Fatal(err)
	}
	if _, err := directWavePause(vault, store, "W-0001", "human:sarav"); err != nil {
		t.Fatal(err)
	}
	rewriteTaskFile(t, vault, "APP-T-0002", func(data map[string]any, body string) (map[string]any, string) {
		return data, body + "\nAmended material.\n"
	})
	if _, err := directWaveResume(vault, store, "W-0001", "human:sarav"); err == nil || !strings.Contains(err.Error(), "changed while paused") {
		t.Fatalf("stale resume err=%v", err)
	}
	idx, err := loadV7Index(vault)
	if err != nil {
		t.Fatal(err)
	}
	if stringField(idx.Waves["W-0001"].Data, "authorization") != "paused" {
		t.Fatal("stale resume un-paused the wave")
	}
	for _, d := range queuedDirectives(t, store, project.ProjectID) {
		if d.RecordID == "APP-T-0002" {
			t.Fatalf("stale resume queued downstream work: %#v", d)
		}
	}
}

func TestDirectWaveAutonomousServePauseResume(t *testing.T) {
	slowTest(t)
	vault, store, project := autonomousWaveFixture(t, []string{"APP-T-0001"}, nil)
	writeDirectTask(t, vault, "APP-T-0001", "W-0001", nil)
	if _, err := directWaveStart(vault, store, "W-0001", "human:sarav"); err != nil {
		t.Fatal(err)
	}
	server := newServeServer(vault, project.RepoRoot, defaultServeAddr, store, nil)
	server.operatorActor = "human:test"
	var paused directStartResult
	servePost(t, server, "/api/actions/projects/"+project.ProjectID+"/waves/W-0001/pause", `{}`, &paused)
	if paused.State != "Paused" || paused.Authorization != "paused" {
		t.Fatalf("serve pause did not pause: %#v", paused)
	}
	var resumed directStartResult
	servePost(t, server, "/api/actions/projects/"+project.ProjectID+"/waves/W-0001/resume", `{}`, &resumed)
	if resumed.Authorization != "authorized" {
		t.Fatalf("serve resume did not reauthorize: %#v", resumed)
	}
	idx, err := loadV7Index(vault)
	if err != nil {
		t.Fatal(err)
	}
	if stringField(idx.Waves["W-0001"].Data, "authorization") != "armed" {
		t.Fatal("serve resume did not restore armed authorization")
	}
}

// writeTaskFileOutOfBand rewrites a task record without refreshing its
// state_rev — the direct file mutation an admission
// guard must catch.
func writeTaskFileOutOfBand(t *testing.T, vault, id string, mutate func(data map[string]any, body string) (map[string]any, string)) {
	t.Helper()
	path := filepath.Join(vault, "work", "tasks", id+".md")
	data, body, err := parseFrontmatterMustRead(path)
	if err != nil {
		t.Fatal(err)
	}
	data, body = mutate(data, body)
	content, err := serializeDocument(data, body, v7FrontmatterOrder["task"])
	if err != nil {
		t.Fatal(err)
	}
	if err := writeText(path, content); err != nil {
		t.Fatal(err)
	}
}

func waveEventFiles(t *testing.T, vault, waveID string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(vault, "events", "*", "*", waveID+"--*.json"))
	if err != nil {
		t.Fatal(err)
	}
	return matches
}

func TestDirectWaveAutonomousLedgerWritesDoNotStaleContract(t *testing.T) {
	vault, store, project := authorityFixture(t)
	writeDirectTask(t, vault, "APP-T-0001", "", nil)
	if _, err := directTaskBackgroundStart(vault, store, "APP-T-0001", "human:sarav"); err != nil {
		t.Fatal(err)
	}
	directive, err := store.RunDirective(project.ProjectID, "APP-T-0001")
	if err != nil || directive == nil || directive.State != "queued" {
		t.Fatalf("missing queued directive: %#v err=%v", directive, err)
	}
	// Sanctioned lifecycle appends: a CAS write refreshes state_rev while the
	// contract pin stays — evidence, work log, generated findings, verification
	// results, and the typed-review receipt are ledger, not contract.
	writeTaskFileOutOfBand(t, vault, "APP-T-0001", func(data map[string]any, body string) (map[string]any, string) {
		body = strings.Replace(body, "| A1 | command: go test ./x | pending | |",
			"| A1 | command: go test ./x | pass | recorded |\n| A1 | typed review execute | pass | [tusker-review-result:abc123] |", 1)
		body += "\n## Evidence\n\n- proof: ran go test ./x\n\n## Work log\n\n- progress noted\n"
		body += "\n## Reviewer findings\n\n" + reviewerFindingGeneratedMarker + "\n\n- rework requested: tighten the check\n"
		data["state_rev"] = v7StateRev(data, body)
		return data, body
	})
	idx, err := loadV7Index(vault)
	if err != nil {
		t.Fatal(err)
	}
	task := idx.Tasks["APP-T-0001"]
	if reason := directWaveTaskStateRevStaleReason(task); reason != "" {
		t.Fatalf("sanctioned ledger writes staled the contract: %q", reason)
	}
	if !runDirectiveMatchesTaskAuthority(vault, task, directive, time.Now().UTC()) {
		t.Fatal("queued directive stopped matching after ledger appends")
	}
	// A stale state_rev alone must still refuse admission.
	writeTaskFileOutOfBand(t, vault, "APP-T-0001", func(data map[string]any, body string) (map[string]any, string) {
		return data, body + "\n## Work log\n\n- another note\n"
	})
	idx, err = loadV7Index(vault)
	if err != nil {
		t.Fatal(err)
	}
	if reason := directWaveTaskStateRevStaleReason(idx.Tasks["APP-T-0001"]); !strings.Contains(reason, "state_rev") {
		t.Fatalf("unrefreshed state_rev was not caught: %q", reason)
	}
}

func TestDirectWaveAutonomousStartReauthorizesStalePausedWave(t *testing.T) {
	slowTest(t)
	vault, store, project := autonomousWaveFixture(t, []string{"APP-T-0001", "APP-T-0002"}, nil)
	writeDirectTask(t, vault, "APP-T-0001", "W-0001", nil)
	writeDirectTask(t, vault, "APP-T-0002", "W-0001", map[string]any{"dependencies": []any{"APP-T-0001:hard"}})
	if _, err := directWaveStart(vault, store, "W-0001", "human:sarav"); err != nil {
		t.Fatal(err)
	}
	if _, err := directWavePause(vault, store, "W-0001", "human:sarav"); err != nil {
		t.Fatal(err)
	}
	// A sanctioned member edit rebinds the task pin but stales the wave
	// authorization: Resume refuses, so Start is the supported recovery.
	rewriteTaskFile(t, vault, "APP-T-0002", func(data map[string]any, body string) (map[string]any, string) {
		return data, body + "\nAmended material.\n"
	})
	if _, err := directWaveResume(vault, store, "W-0001", "human:sarav"); err == nil || !strings.Contains(err.Error(), "changed while paused") {
		t.Fatalf("stale resume err=%v", err)
	}
	result, err := directWaveStart(vault, store, "W-0001", "operator:ops")
	if err != nil {
		t.Fatalf("stale paused wave start: %v", err)
	}
	if result.Authorization != "authorized" || result.State != "Waiting" {
		t.Fatalf("reauthorization result=%#v", result)
	}
	idx, err := loadV7Index(vault)
	if err != nil {
		t.Fatal(err)
	}
	wave := idx.Waves["W-0001"]
	newFP, newAt := stringField(wave.Data, "authorization_fingerprint"), stringField(wave.Data, "authorized_at")
	if stringField(wave.Data, "authorization") != "armed" || newFP == "" || newAt == "" || stringField(wave.Data, "authorized_by") != "operator:ops" {
		t.Fatalf("stale paused wave was not reauthorized: %#v", wave.Data)
	}
	// The frontier directive queued under the superseded authorization must be
	// re-bound to the new one — it can never match the old fingerprint again.
	directive, err := store.RunDirective(project.ProjectID, "APP-T-0001")
	if err != nil || directive == nil || directive.State != "queued" {
		t.Fatalf("frontier directive missing after reauthorization: %#v err=%v", directive, err)
	}
	if directive.AuthorizationFingerprint != newFP || directive.WaveAuthorizedAt != newAt {
		t.Fatalf("queued directive was not re-bound to the new authorization: %#v", directive)
	}
	task := idx.Tasks["APP-T-0001"]
	if !runDirectiveMatchesTaskAuthority(vault, task, directive, time.Now().UTC()) {
		t.Fatal("re-bound frontier directive does not admit under the new authorization")
	}
	events := waveEventFiles(t, vault, "W-0001")
	var replaced string
	found := false
	for _, path := range events {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var event map[string]any
		if err := json.Unmarshal(raw, &event); err != nil {
			t.Fatal(err)
		}
		payload, _ := event["payload"].(map[string]any)
		if payload["authorization"] == "armed" && stringField(payload, "replaced_authorization") != "" {
			found = true
			replaced = stringField(payload, "replaced_authorization")
		}
	}
	if !found || replaced != "paused" {
		t.Fatalf("replacement authorization event missing or wrong: found=%t replaced=%q events=%v", found, replaced, events)
	}
}

func TestDirectWaveAutonomousStartCommitsWaveAndEventAtomically(t *testing.T) {
	slowTest(t)
	vault, store, _ := autonomousWaveFixture(t, []string{"APP-T-0001"}, nil)
	writeDirectTask(t, vault, "APP-T-0001", "W-0001", nil)
	wavePath := filepath.Join(vault, "work", "waves", "W-0001.md")
	before, err := os.ReadFile(wavePath)
	if err != nil {
		t.Fatal(err)
	}
	directWaveStartInjectCommitFailAfter = 1
	_, err = directWaveStart(vault, store, "W-0001", "human:sarav")
	directWaveStartInjectCommitFailAfter = 0
	if err == nil {
		t.Fatal("injected commit failure did not surface")
	}
	after, err := os.ReadFile(wavePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("wave document was committed despite the transaction failure")
	}
	if events := waveEventFiles(t, vault, "W-0001"); len(events) != 0 {
		t.Fatalf("audit event survived the rolled-back transaction: %v", events)
	}
	result, err := directWaveStart(vault, store, "W-0001", "human:sarav")
	if err != nil {
		t.Fatalf("retry after rolled-back start failed: %v", err)
	}
	if result.Authorization != "authorized" {
		t.Fatalf("retry result=%#v", result)
	}
	events := waveEventFiles(t, vault, "W-0001")
	if len(events) != 1 {
		t.Fatalf("retry did not land exactly one audit event: %v", events)
	}
	raw, err := os.ReadFile(events[0])
	if err != nil {
		t.Fatal(err)
	}
	var event map[string]any
	if err := json.Unmarshal(raw, &event); err != nil {
		t.Fatal(err)
	}
	payload, _ := event["payload"].(map[string]any)
	if payload["authorization"] != "armed" {
		t.Fatalf("audit event does not record the armed authorization: %s", raw)
	}
}
