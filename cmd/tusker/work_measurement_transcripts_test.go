package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func transcriptReport() WorkMeasurement {
	return WorkMeasurement{ProjectID: "project", TaskIDs: []string{"AAA-T-0001", "AAA-T-0002"}, Complete: true}
}
func transcriptManifest(t *testing.T, files ...WorkMeasurementTranscriptInput) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "manifest.json")
	data, _ := json.Marshal(WorkMeasurementTranscriptManifest{Schema: "tusker.transcript-manifest/v1", Files: files})
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
func transcriptInput(t *testing.T, name, provider string) WorkMeasurementTranscriptInput {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("testdata/work_measurement/transcripts", name))
	if err != nil {
		t.Fatal(err)
	}
	return WorkMeasurementTranscriptInput{Path: path, Provider: provider, ProjectID: "project", Repository: "/redacted/repo"}
}
func TestWorkMeasurementTranscriptsCandidatesAndPartialUsage(t *testing.T) {
	report := transcriptReport()
	in := transcriptInput(t, "codex.jsonl", "codex")
	if err := ApplyWorkMeasurementTranscripts(&report, transcriptManifest(t, in, in)); err != nil {
		t.Fatal(err)
	}
	if len(report.Transcripts) != 1 {
		t.Fatalf("duplicate selection counted: %d", len(report.Transcripts))
	}
	got := report.Transcripts[0]
	if got.Attribution.State != "candidate" || got.Attribution.Basis != "textual_task_mention" {
		t.Fatalf("failed or quoted command attributed: %+v", got.Attribution)
	}
	if report.Complete || got.Complete || len(got.Usage) != 2 {
		t.Fatalf("partial records lost: %+v", got)
	}
	if got.Usage[0].Semantics != "cumulative" || *got.Usage[0].CachedInputTokens.Value != 40 || *got.Usage[1].TotalTokens.Value != 6 {
		t.Fatal("usage semantics/reset not preserved")
	}
	if *got.HumanTurns.Value != 1 || got.HumanTurns.Availability != "partial" {
		t.Fatal("wrong human turns")
	}
	if len(report.Commands) != 1 || report.Commands[0].Outcome != "failure" {
		t.Fatalf("failed command missing: %+v", report.Commands)
	}
}
func TestWorkMeasurementTranscriptsObservedMultiTaskAndHumanTurns(t *testing.T) {
	report := transcriptReport()
	if err := ApplyWorkMeasurementTranscripts(&report, transcriptManifest(t, transcriptInput(t, "claude.jsonl", "claude"))); err != nil {
		t.Fatal(err)
	}
	got := report.Transcripts[0]
	if got.Attribution.State != "ambiguous" || got.Attribution.Basis != "observed_structured_command" || len(got.TaskIDs) != 2 {
		t.Fatalf("expected unallocated multi-task: %+v", got)
	}
	if *got.HumanTurns.Value != 1 {
		t.Fatal("tool or injected message counted as human")
	}
	if got.Usage[0].OutputTokens.Value == nil || *got.Usage[0].OutputTokens.Value != 0 {
		t.Fatal("explicit zero lost")
	}
	if len(report.Tasks) != 0 {
		t.Fatal("transcript manufactured task ownership")
	}
}
func TestWorkMeasurementTranscriptsManagedDedup(t *testing.T) {
	report := transcriptReport()
	report.TaskIDs = []string{"AAA-T-0001"}
	report.Tasks = []WorkMeasurementTask{{TaskID: "AAA-T-0001", Attempts: []WorkMeasurementAttempt{{SessionID: "redacted-claude", Provider: "claude"}}}}
	in := transcriptInput(t, "claude.jsonl", "claude")
	copyPath := filepath.Join(t.TempDir(), "copy.jsonl")
	data, _ := os.ReadFile(in.Path)
	data = []byte(strings.ReplaceAll(string(data), "AAA-T-0002", "AAA-T-0001"))
	if err := os.WriteFile(copyPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	in.Path = filepath.Join(filepath.Dir(copyPath), "original.jsonl")
	if err := os.WriteFile(in.Path, data, 0600); err != nil {
		t.Fatal(err)
	}
	copyIn := in
	copyIn.Path = copyPath
	if err := ApplyWorkMeasurementTranscripts(&report, transcriptManifest(t, in, copyIn)); err != nil {
		t.Fatal(err)
	}
	if len(report.Transcripts) != 1 || len(report.Transcripts[0].Usage) != 0 || report.Transcripts[0].Attribution.Basis != "managed_session_identity" || report.Transcripts[0].Attribution.State != "linked" {
		t.Fatalf("managed double count: %+v", report.Transcripts)
	}
	if !report.Complete || !report.Transcripts[0].Complete {
		t.Fatal("identical complete session copies lost completeness")
	}
	got := BuildWorkMeasurementMetrics(report, nil).HumanTurns
	if got.Value == nil || *got.Value != 1 || got.Availability != "observed" {
		t.Fatalf("identical session copies lost exact human count: %+v", got)
	}
}
func TestWorkMeasurementTranscriptsIsolationAndBounds(t *testing.T) {
	dir := t.TempDir()
	regular := filepath.Join(dir, "regular.jsonl")
	os.WriteFile(regular, []byte(`{"type":"session_meta","payload":{"id":"s","cwd":"/other/repo"}}`+"\n"), 0600)
	link := filepath.Join(dir, "alias")
	if err := os.Symlink(regular, link); err != nil {
		t.Fatal(err)
	}
	in := WorkMeasurementTranscriptInput{Path: link, Provider: "codex", ProjectID: "project", Repository: "/redacted/repo"}
	report := transcriptReport()
	if err := ApplyWorkMeasurementTranscripts(&report, transcriptManifest(t, in)); err != nil {
		t.Fatal(err)
	}
	if report.Complete || !strings.Contains(strings.Join(report.Transcripts[0].Diagnostics, " "), "symlink") {
		t.Fatal("symlink escaped")
	}
	in.Path = regular
	report = transcriptReport()
	ApplyWorkMeasurementTranscripts(&report, transcriptManifest(t, in))
	if report.Complete || len(report.Transcripts[0].TaskIDs) != 0 {
		t.Fatal("foreign repository imported")
	}
	in.ProjectID = "other-project"
	report = transcriptReport()
	ApplyWorkMeasurementTranscripts(&report, transcriptManifest(t, in))
	if report.Complete || len(report.Transcripts[0].Usage) > 0 {
		t.Fatal("foreign project imported")
	}
	data, err := readWorkTranscriptFile(regular, 12)
	if err == nil || len(data) > 12 {
		t.Fatal("bounded reader exceeded selection")
	}
}
func TestWorkMeasurementTranscriptsUnsupportedMissingAndChild(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		usage         int
	}{
		{"unsupported", `{"type":"session_meta","version":"99","payload":{"id":"s"}}`, 0},
		{"shape", `{"whatever":"AAA-T-0001"}`, 0},
		{"child", `{"type":"session_meta","payload":{"id":"child","parent_thread_id":"parent"}}` + "\n" + `{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":0}}}}`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "session.jsonl")
			os.WriteFile(path, []byte(tc.content+"\n"), 0600)
			report := transcriptReport()
			in := WorkMeasurementTranscriptInput{Path: path, Provider: "codex", ProjectID: "project", Repository: "/redacted/repo"}
			if err := ApplyWorkMeasurementTranscripts(&report, transcriptManifest(t, in)); err != nil {
				t.Fatal(err)
			}
			got := report.Transcripts[0]
			if len(got.Usage) != tc.usage {
				t.Fatal("unsupported record generated usage")
			}
			if tc.name == "child" {
				if got.ParentSessionID != "parent" || got.Usage[0].Accounting != "unknown" || got.Usage[0].OutputTokens.Value != nil {
					t.Fatal("child accounting/missing field fabricated")
				}
			} else if got.Complete {
				t.Fatal("unsupported input reported complete")
			}
		})
	}
	report := transcriptReport()
	in := WorkMeasurementTranscriptInput{Path: filepath.Join(t.TempDir(), "missing"), Provider: "codex", ProjectID: "project", Repository: "/redacted/repo"}
	ApplyWorkMeasurementTranscripts(&report, transcriptManifest(t, in))
	if report.Complete || len(report.Transcripts[0].Usage) > 0 {
		t.Fatal("unreadable input became zero work")
	}
}

func TestWorkMeasurementTranscriptsRejectedIdentityNeverManaged(t *testing.T) {
	for _, content := range []string{
		`{"type":"session_meta","payload":{"id":"managed","cwd":"/foreign"}}`,
		`{"type":"session_meta","payload":{"id":"managed"}}` + "\n" + `{"type":"event_msg","payload":{"type":"user_message","message":"AAA-T-0001 AAA-T-0002"}}`,
	} {
		report := transcriptReport()
		report.Tasks = []WorkMeasurementTask{{TaskID: "AAA-T-0001", Attempts: []WorkMeasurementAttempt{{Provider: "codex", SessionID: "managed"}}}}
		path := filepath.Join(t.TempDir(), "session.jsonl")
		os.WriteFile(path, []byte(content), 0600)
		in := WorkMeasurementTranscriptInput{Path: path, Provider: "codex", ProjectID: "project", Repository: "/redacted/repo"}
		if err := ApplyWorkMeasurementTranscripts(&report, transcriptManifest(t, in)); err != nil {
			t.Fatal(err)
		}
		if report.Transcripts[0].Attribution.State == "linked" {
			t.Fatal("rejected/ambiguous transcript upgraded by managed identity")
		}
	}
}
func TestWorkMeasurementTranscriptsChangingSource(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	os.WriteFile(path, []byte("original\n"), 0600)
	data, err := readWorkTranscriptFileAfterRead(path, 1024, func() { os.WriteFile(path, []byte("changed source is longer\n"), 0600) })
	if err == nil || !strings.Contains(err.Error(), "changed") || string(data) != "original\n" {
		t.Fatalf("changing source not reported: %q %v", data, err)
	}
}
func TestWorkMeasurementTranscriptsInnerShapeAndClaudeRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "unknown.jsonl")
	os.WriteFile(path, []byte(`{"type":"event_msg","payload":{"type":"future_unknown"}}`), 0600)
	report := transcriptReport()
	in := WorkMeasurementTranscriptInput{Path: path, Provider: "codex", ProjectID: "project", Repository: "/redacted/repo"}
	ApplyWorkMeasurementTranscripts(&report, transcriptManifest(t, in))
	if report.Complete || report.Transcripts[0].HumanTurns.Value != nil {
		t.Fatal("unknown inner shape became zero human work")
	}
	os.WriteFile(path, []byte(`{"type":"user","version":"2.1.7","sessionId":"release","message":{"content":"real human"}}`), 0600)
	in.Provider = "claude"
	report = transcriptReport()
	ApplyWorkMeasurementTranscripts(&report, transcriptManifest(t, in))
	if !report.Complete || *report.Transcripts[0].HumanTurns.Value != 1 {
		t.Fatal("Claude app release rejected as schema")
	}
}

func TestWorkMeasurementTranscriptsCanonicalParentAlias(t *testing.T) {
	dir := t.TempDir()
	selected := filepath.Join(dir, "selected")
	other := filepath.Join(dir, "other")
	if err := os.Mkdir(selected, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	content := []byte(`{"type":"session_meta","payload":{"id":"alias-session"}}` + "\n")
	if err := os.WriteFile(filepath.Join(selected, "session.jsonl"), content, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "session.jsonl"), []byte("private unselected"), 0600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "parent-alias")
	if err := os.Symlink(selected, alias); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(alias, "session.jsonl")
	data, err := readWorkTranscriptFile(path, 1024)
	if err != nil || string(data) != string(content) {
		t.Fatalf("explicit parent alias rejected: %q %v", data, err)
	}
	in := WorkMeasurementTranscriptInput{Path: path, Provider: "codex", ProjectID: "project", Repository: "/redacted/repo"}
	direct := in
	direct.Path = filepath.Join(selected, "session.jsonl")
	report := transcriptReport()
	if err := ApplyWorkMeasurementTranscripts(&report, transcriptManifest(t, in, direct)); err != nil {
		t.Fatal(err)
	}
	if len(report.Transcripts) != 1 || !report.Complete {
		t.Fatalf("canonical selections not deduplicated: %+v", report)
	}
	_, err = readWorkTranscriptFileAfterRead(path, 1024, func() {
		if e := os.Remove(alias); e != nil {
			t.Fatal(e)
		}
		if e := os.Symlink(other, alias); e != nil {
			t.Fatal(e)
		}
	})
	if err == nil || !strings.Contains(err.Error(), "parent changed") {
		t.Fatalf("retargeted parent not detected: %v", err)
	}
	leaf := filepath.Join(selected, "leaf-link")
	if err := os.Symlink(filepath.Join(other, "session.jsonl"), leaf); err != nil {
		t.Fatal(err)
	}
	data, err = readWorkTranscriptFile(leaf, 1024)
	if err == nil || len(data) != 0 {
		t.Fatal("leaf symlink escaped canonical selection")
	}
}

func TestWorkMeasurementTranscriptsOutOfCohortTaskRemainsAmbiguous(t *testing.T) {
	for _, tc := range []struct {
		provider string
		content  string
	}{
		{"codex", `{"type":"session_meta","payload":{"id":"managed","cwd":"/redacted/repo"}}
{"type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"done-other","arguments":"{\"cmd\":\"tusker done AAA-T-0002\"}"}}
{"type":"response_item","payload":{"type":"function_call_output","call_id":"done-other","output":"Process exited with code 0"}}
`},
		{"claude", `{"type":"assistant","sessionId":"managed","cwd":"/redacted/repo","message":{"content":[{"type":"tool_use","name":"Bash","id":"done-other","input":{"command":"tusker done AAA-T-0002"}}]}}
{"type":"user","sessionId":"managed","message":{"content":[{"type":"tool_result","tool_use_id":"done-other","is_error":false,"content":"Task moved to review"}]}}
`},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			for _, otherTask := range []string{"AAA-T-0002", "AAA-T-0001"} {
				t.Run(otherTask, func(t *testing.T) {
					path := filepath.Join(t.TempDir(), "session.jsonl")
					content := strings.ReplaceAll(tc.content, "AAA-T-0002", otherTask)
					if err := os.WriteFile(path, []byte(content), 0600); err != nil {
						t.Fatal(err)
					}
					report := transcriptReport()
					report.TaskIDs = []string{"AAA-T-0001"}
					report.Tasks = []WorkMeasurementTask{{TaskID: "AAA-T-0001", Attempts: []WorkMeasurementAttempt{{Provider: tc.provider, SessionID: "managed"}}}}
					in := WorkMeasurementTranscriptInput{Path: path, Provider: tc.provider, ProjectID: "project", Repository: "/redacted/repo"}
					if err := ApplyWorkMeasurementTranscripts(&report, transcriptManifest(t, in)); err != nil {
						t.Fatal(err)
					}
					got := report.Transcripts[0]
					want := "ambiguous"
					if otherTask == "AAA-T-0001" {
						want = "linked"
					}
					if !got.Complete || got.Attribution.State != want {
						t.Fatalf("attribution = %+v, complete = %v; want %s", got.Attribution, got.Complete, want)
					}
					if len(got.TaskIDs) != 1 || got.TaskIDs[0] != "AAA-T-0001" {
						t.Fatalf("out-of-cohort task exported as an allocation: %v", got.TaskIDs)
					}
					if len(report.Commands) != 1 || report.Commands[0].Outcome != "success" {
						t.Fatalf("structured successful command lost: %+v", report.Commands)
					}
					if report.Commands[0].TaskID == "AAA-T-0002" {
						t.Fatal("out-of-cohort command allocated to task")
					}
				})
			}
		})
	}
}

func TestWorkMeasurementTranscriptsConflictingSessionCopiesHideHumanTotal(t *testing.T) {
	base := `{"type":"user","uuid":"human-1","sessionId":"managed","cwd":"/redacted/repo","message":{"content":"AAA-T-0001"}}
{"type":"assistant","uuid":"command","sessionId":"managed","message":{"content":[{"type":"tool_use","name":"Bash","id":"done","input":{"command":"tusker done AAA-T-0001"}}]}}
{"type":"user","uuid":"result","sessionId":"managed","message":{"content":[{"type":"tool_result","tool_use_id":"done","is_error":false,"content":"Task moved to review"}]}}
`
	for _, tc := range []struct {
		name   string
		suffix string
	}{
		{"different human count", `{"type":"user","uuid":"human-2","sessionId":"managed","message":{"content":"Another request"}}` + "\n"},
		{"incomplete", "{malformed\n"},
	} {
		for _, reverse := range []bool{false, true} {
			name := tc.name + "/complete-first"
			if reverse {
				name = tc.name + "/other-first"
			}
			t.Run(name, func(t *testing.T) {
				dir := t.TempDir()
				inputs := []WorkMeasurementTranscriptInput{}
				for i, content := range []string{base, base + tc.suffix} {
					path := filepath.Join(dir, []string{"first.jsonl", "second.jsonl"}[i])
					if err := os.WriteFile(path, []byte(content), 0600); err != nil {
						t.Fatal(err)
					}
					inputs = append(inputs, WorkMeasurementTranscriptInput{Path: path, Provider: "claude", ProjectID: "project", Repository: "/redacted/repo"})
				}
				if reverse {
					inputs[0], inputs[1] = inputs[1], inputs[0]
				}
				report := transcriptReport()
				report.TaskIDs = []string{"AAA-T-0001"}
				report.Tasks = []WorkMeasurementTask{{TaskID: "AAA-T-0001", Attempts: []WorkMeasurementAttempt{{Provider: "claude", SessionID: "managed"}}}}
				if err := ApplyWorkMeasurementTranscripts(&report, transcriptManifest(t, inputs...)); err != nil {
					t.Fatal(err)
				}
				if len(report.Transcripts) != 1 || len(report.Commands) != 1 || len(report.Transcripts[0].Usage) != 0 {
					t.Fatalf("duplicate session observations allocated twice: %+v", report)
				}
				got := BuildWorkMeasurementMetrics(report, nil).HumanTurns
				if report.Complete || report.Transcripts[0].Complete || got.Value != nil || got.Availability != "unknown" {
					t.Fatalf("conflicting session observations became an exact human total: %+v", got)
				}
			})
		}
	}
}
