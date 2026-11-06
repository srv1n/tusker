package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkMeasurementUsagePresenceParser(t *testing.T) {
	cases := []struct {
		name, raw                              string
		input, output, total                   int
		inputSource, outputSource, totalSource string
	}{
		{name: "observed zero", raw: `{"usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0}}`, inputSource: "observed", outputSource: "observed", totalSource: "observed"},
		{name: "absent", raw: `{"usage":{}}`},
		{name: "malformed", raw: `{"usage":{"input_tokens":"0","output_tokens":false,"total_tokens":null}}`},
		{name: "negative fractional overflow", raw: `{"usage":{"input_tokens":-1,"output_tokens":1.5,"total_tokens":1e100}}`},
		{name: "rounded fractional", raw: `{"input_tokens":1.0000000000000001}`},
		{name: "exponent integer zero", raw: `{"input_tokens":0e3}`, inputSource: "observed"},
		{name: "partial zero", raw: `{"usage":{"input_tokens":0}}`, inputSource: "observed"},
		{name: "partial positive", raw: `{"usage":{"input_tokens":7}}`, input: 7, inputSource: "observed"},
		{name: "derived", raw: `{"usage":{"input_tokens":7,"output_tokens":0}}`, input: 7, total: 7, inputSource: "observed", outputSource: "observed", totalSource: "derived"},
		{name: "derived zero", raw: `{"usage":{"input_tokens":0,"output_tokens":0}}`, inputSource: "observed", outputSource: "observed", totalSource: "derived"},
		{name: "explicit total zero wins", raw: `{"usage":{"input_tokens":7,"output_tokens":2,"total_tokens":0}}`, input: 7, output: 2, inputSource: "observed", outputSource: "observed", totalSource: "observed"},
		{name: "aliases and maxima", raw: `{"usage":[{"prompt_tokens":0,"completionTokens":2},{"input_tokens":3,"output_tokens":1}]}`, input: 3, output: 2, total: 5, inputSource: "observed", outputSource: "observed", totalSource: "derived"},
		{name: "bad JSON", raw: `{"input_tokens":0} trailing`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := extractUsageCounters(json.RawMessage(tc.raw))
			if got.inputTokens != tc.input || got.outputTokens != tc.output || got.totalTokens != tc.total || got.inputSource != tc.inputSource || got.outputSource != tc.outputSource || got.totalSource != tc.totalSource {
				t.Fatalf("usage %#v; expected counters %d/%d/%d sources %q/%q/%q", got, tc.input, tc.output, tc.total, tc.inputSource, tc.outputSource, tc.totalSource)
			}
			wantAny := tc.inputSource != "" || tc.outputSource != "" || tc.totalSource != ""
			if got.hasAny() != wantAny {
				t.Fatalf("hasAny=%v wanted %v", got.hasAny(), wantAny)
			}
		})
	}
	maxToken := int(^uint(0) >> 1)
	got := extractUsageCounters(json.RawMessage(fmt.Sprintf(`{"input_tokens":%d,"output_tokens":1}`, maxToken)))
	if got.inputTokens != maxToken || got.totalSource != "" {
		t.Fatalf("derived total overflow accepted: %#v", got)
	}
}

func presenceStore(t *testing.T) (string, *RuntimeStore) {
	t.Helper()
	root := t.TempDir()
	store, err := OpenRuntimeStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.UpsertRun(RunStatus{ProjectID: "presence", RecordID: "APP-T-0001", ActiveAttemptID: "presence-attempt", Runner: "codex"}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveAttempt(RunAttempt{AttemptID: "presence-attempt", ProjectID: "presence", RecordID: "APP-T-0001", Runner: "codex"}); err != nil {
		t.Fatal(err)
	}
	return root, store
}
func presenceTurn(id string, u turnUsageCounters) RunTurn {
	return RunTurn{ProjectID: "presence", RecordID: "APP-T-0001", AttemptID: "presence-attempt", TurnID: id, InputTokens: u.inputTokens, OutputTokens: u.outputTokens, TotalTokens: u.totalTokens, InputTokensSource: u.inputSource, OutputTokensSource: u.outputSource, TotalTokensSource: u.totalSource}
}

func TestWorkMeasurementUsagePresenceStoreAndMeasurement(t *testing.T) {
	root, store := presenceStore(t)
	for id, raw := range map[string]string{"zero": `{"input_tokens":0,"output_tokens":0,"total_tokens":0}`, "derived": `{"input_tokens":3,"output_tokens":0}`, "partial": `{"input_tokens":0,"output_tokens":"bad"}`} {
		if err := store.SaveTurn(presenceTurn(id, extractUsageCounters(json.RawMessage(raw)))); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SaveTurn(presenceTurn("missing", turnUsageCounters{})); err != nil {
		t.Fatal(err)
	}
	if _, err := store.exec(`INSERT INTO turns(attempt_id,project_id,record_id,turn_id,input_tokens,output_tokens,total_tokens) VALUES('presence-attempt','presence','APP-T-0001','legacy-positive',5,0,5),('presence-attempt','presence','APP-T-0001','legacy-zero',0,0,0)`); err != nil {
		t.Fatal(err)
	}
	turns, err := store.ListTurnsForRun("presence", "APP-T-0001")
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]RunTurn{}
	for _, turn := range turns {
		byID[turn.TurnID] = turn
	}
	if byID["zero"].InputTokensSource != "observed" || byID["derived"].TotalTokensSource != "derived" || byID["legacy-zero"].InputTokensSource != "" || byID["legacy-positive"].InputTokensSource != "observed" || byID["legacy-positive"].OutputTokensSource != "" {
		t.Fatalf("presence lost in reader: %+v", byID)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	before := workMeasurementFingerprint(t, root)
	report, err := CollectWorkMeasurement(WorkMeasurementCollectOptions{StateRoot: root, ProjectID: "presence", TaskIDs: []string{"APP-T-0001"}})
	if err != nil {
		t.Fatal(err)
	}
	usage := map[string]WorkMeasurementUsage{}
	for _, u := range report.Tasks[0].Attempts[0].Usage {
		usage[strings.TrimPrefix(u.ID, "presence-attempt:")] = u
	}
	zero := usage["zero"].InputTokens
	if zero.Value == nil || *zero.Value != 0 || zero.Availability != "available" || len(zero.Sources) == 0 {
		t.Fatalf("explicit zero missing: %+v", zero)
	}
	for _, id := range []string{"missing", "legacy-zero"} {
		if usage[id].InputTokens.Value != nil || usage[id].InputTokens.Availability != "missing" {
			t.Fatalf("historical/missing became zero: %s %+v", id, usage[id])
		}
	}
	if usage["legacy-positive"].InputTokens.Value == nil || *usage["legacy-positive"].InputTokens.Value != 5 || usage["legacy-positive"].OutputTokens.Value != nil {
		t.Fatal("historical per-field semantics regressed")
	}
	if usage["partial"].OutputTokens.Value != nil || usage["partial"].TotalTokens.Value != nil || usage["derived"].TotalTokens.Reason != "derived_sum_of_input_and_output_tokens" {
		t.Fatal("partial or derived usage misrepresented")
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"value":0,"availability":"available"`) || !strings.Contains(string(encoded), `"value":null,"availability":"missing"`) {
		t.Fatal("JSON collapsed explicit zero/missing")
	}
	after := workMeasurementFingerprint(t, root)
	if len(before) != len(after) {
		t.Fatal("collection changed file set")
	}
	for path, digest := range before {
		if after[path] != digest {
			t.Fatalf("collection modified %s", path)
		}
	}
}

func TestWorkMeasurementUsagePresenceHistoricalMigration(t *testing.T) {
	root, store := presenceStore(t)
	if _, err := store.exec(`INSERT INTO turns(attempt_id,project_id,record_id,turn_id,input_tokens,total_tokens) VALUES('presence-attempt','presence','APP-T-0001','old-zero',0,0),('presence-attempt','presence','APP-T-0001','old-positive',9,9)`); err != nil {
		t.Fatal(err)
	}
	for _, col := range []string{"input_tokens_source", "output_tokens_source", "total_tokens_source"} {
		if _, err := store.exec("ALTER TABLE turns DROP COLUMN " + col); err != nil {
			t.Fatal(err)
		}
	}
	store.Close()
	before := workMeasurementFingerprint(t, root)
	readonly, err := OpenRuntimeStoreReadOnly(root)
	if err != nil {
		t.Fatal(err)
	}
	turns, err := readonly.ListTurnsForAttempt("presence-attempt")
	readonly.Close()
	if err != nil {
		t.Fatal(err)
	}
	for _, turn := range turns {
		if turn.InputTokens == 0 && turn.InputTokensSource != "" {
			t.Fatal("old zero presence inferred")
		}
		if turn.InputTokens > 0 && turn.InputTokensSource != "observed" {
			t.Fatal("old positive lost")
		}
	}
	after := workMeasurementFingerprint(t, root)
	for path, digest := range before {
		if after[path] != digest {
			t.Fatal("read-only old-schema read migrated store")
		}
	}
	migrated, err := OpenRuntimeStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer migrated.Close()
	var sources string
	if err := migrated.queryRowScan(`SELECT input_tokens_source||output_tokens_source||total_tokens_source FROM turns WHERE turn_id='old-positive'`, nil, &sources); err != nil {
		t.Fatal(err)
	}
	if sources != "" {
		t.Fatal("migration backfilled historical sources")
	}
	turns, err = migrated.ListTurnsForRun("presence", "APP-T-0001")
	if err != nil || len(turns) != 2 {
		t.Fatalf("migration lost old rows: %+v %v", turns, err)
	}
}

func TestWorkMeasurementUsagePresenceReplayMaxima(t *testing.T) {
	_, store := presenceStore(t)
	for _, raw := range []string{`{"input_tokens":8,"output_tokens":2}`, `{"input_tokens":0,"output_tokens":0,"total_tokens":0}`, `{"input_tokens":4,"output_tokens":1,"total_tokens":5}`, `{"input_tokens":-1,"output_tokens":"bad"}`, `{"total_tokens":10}`} {
		if err := store.SaveTurn(presenceTurn("replay", extractUsageCounters(json.RawMessage(raw)))); err != nil {
			t.Fatal(err)
		}
	}
	turns, err := store.ListTurnsForAttempt("presence-attempt")
	if err != nil {
		t.Fatal(err)
	}
	got := turns[0]
	if got.InputTokens != 8 || got.OutputTokens != 2 || got.TotalTokens != 10 || got.TotalTokensSource != "observed" {
		t.Fatalf("replay reduced maxima or lost provider provenance: %+v", got)
	}
	if err := store.SaveTurn(presenceTurn("replay", extractUsageCounters(json.RawMessage(`{"input_tokens":8,"output_tokens":2}`)))); err != nil {
		t.Fatal(err)
	}
	turns, err = store.ListTurnsForAttempt("presence-attempt")
	if err != nil || turns[0].TotalTokensSource != "observed" {
		t.Fatal("derived replay downgraded observed total")
	}
}

func TestWorkMeasurementUsagePresenceLiveProviders(t *testing.T) {
	_, store := presenceStore(t)
	usage := extractUsageCounters(json.RawMessage(`{"input_tokens":0,"output_tokens":0,"total_tokens":0}`))
	usage.turnID = "codex-zero"
	codex := &codexLiveHandle{projectID: "presence", recordID: "APP-T-0001", attemptID: "presence-attempt", threadID: "session", turnIndex: 0, runtimeStore: store}
	codex.recordTurnUsage("test", "2026-01-01T00:00:00Z", usage)
	claude := &claudeLiveHandle{projectID: "presence", recordID: "APP-T-0001", attemptID: "presence-attempt", sessionRef: "session", turnID: "claude-zero", turnIndex: 1, runtimeStore: store}
	claude.observeStreamPayload(map[string]any{"usage": map[string]any{"input_tokens": float64(0), "output_tokens": float64(0)}})
	turns, err := store.ListTurnsForAttempt("presence-attempt")
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 2 {
		t.Fatalf("live explicit zeros not recorded: %+v", turns)
	}
	for _, turn := range turns {
		if turn.InputTokensSource != "observed" || turn.OutputTokensSource != "observed" || turn.InputTokens != 0 || turn.OutputTokens != 0 {
			t.Fatalf("live presence lost: %+v", turn)
		}
		if turn.TurnID == "claude-zero" && turn.TotalTokensSource != "derived" {
			t.Fatal("Claude computed total appeared observed")
		}
	}
}

func TestWorkMeasurementUsagePresenceExecIngestion(t *testing.T) {
	store, daemon, run, _ := codexExecGovernorFixture(t)
	defer store.Close()
	raw := strings.Join([]string{
		`{"type":"turn.usage","turn_id":"zero","usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0}}`,
		`{"type":"turn.completed","turn_id":"derived","usage":{"input_tokens":5,"output_tokens":0}}`,
		`{"type":"turn.usage","turn_id":"derived","usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0}}`,
		`{"type":"turn.completed","turn_id":"unknown","usage":{"input_tokens":-1,"output_tokens":"bad"}}`, ""}, "\n")
	if err := os.WriteFile(run.RawLogPath, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	if changed, err := daemon.ingestCodexExecRawLog(run); err != nil || !changed {
		t.Fatalf("first ingest: %v %v", changed, err)
	}
	turns, err := store.ListTurnsForAttempt(run.ActiveAttemptID)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]RunTurn{}
	for _, turn := range turns {
		byID[turn.TurnID] = turn
	}
	if byID["zero"].InputTokensSource != "observed" || byID["zero"].TotalTokensSource != "observed" {
		t.Fatal("exec all-zero observation skipped")
	}
	if byID["derived"].InputTokens != 5 || byID["derived"].TotalTokens != 5 || byID["derived"].TotalTokensSource != "derived" {
		t.Fatalf("exec maxima/provenance regressed: %+v", byID["derived"])
	}
	if byID["unknown"].InputTokensSource != "" || byID["unknown"].TotalTokensSource != "" {
		t.Fatal("malformed/negative usage appeared observed")
	}
	fresh := &Daemon{store: store, stateRoot: daemon.stateRoot}
	if changed, err := fresh.ingestCodexExecRawLog(run); err != nil || changed {
		t.Fatalf("restart replay not idempotent: %v %v", changed, err)
	}
	if err := os.WriteFile(run.RawLogPath, []byte(raw+`{"type":"turn.usage","turn_id":"unknown","usage":{"input_tokens":0}}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if changed, err := fresh.ingestCodexExecRawLog(run); err != nil || !changed {
		t.Fatalf("late zero observation not captured: %v %v", changed, err)
	}
	turns, err = store.ListTurnsForAttempt(run.ActiveAttemptID)
	if err != nil {
		t.Fatal(err)
	}
	for _, turn := range turns {
		if turn.TurnID == "unknown" && turn.InputTokensSource != "observed" {
			t.Fatal("unknown-to-zero replay transition lost")
		}
	}
	sink, err := os.ReadFile(filepath.Clean(run.EventSinkPath))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sink), `"input_tokens_source":"observed"`) {
		t.Fatal("normalized event omitted presence")
	}
}

func TestWorkMeasurementUsagePresenceLegacyEqualDerivedReplay(t *testing.T) {
	_, store := presenceStore(t)
	if _, err := store.exec(`INSERT INTO turns(attempt_id,project_id,record_id,turn_id,input_tokens,output_tokens,total_tokens) VALUES('presence-attempt','presence','APP-T-0001','legacy-replay',8,2,10)`); err != nil {
		t.Fatal(err)
	}
	replay := presenceTurn("legacy-replay", extractUsageCounters(json.RawMessage(`{"input_tokens":8,"output_tokens":2}`)))
	if replay.TotalTokensSource != "derived" {
		t.Fatal("fixture must challenge equal derived replay")
	}
	if err := store.SaveTurn(replay); err != nil {
		t.Fatal(err)
	}
	turns, err := store.ListTurnsForAttempt("presence-attempt")
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 1 || turns[0].TotalTokens != 10 || turns[0].TotalTokensSource != "observed" {
		t.Fatalf("equal derived replay downgraded legacy observed total: %+v", turns)
	}
	var storedSource string
	if err := store.queryRowScan(`SELECT total_tokens_source FROM turns WHERE turn_id='legacy-replay'`, nil, &storedSource); err != nil {
		t.Fatal(err)
	}
	if storedSource != "" {
		t.Fatalf("legacy source was rewritten by derived replay: %q", storedSource)
	}
}
