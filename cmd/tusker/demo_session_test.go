package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// This fixture drives the real detached Codex exec adapter twice. The fake
// executable rejects misplaced resume flags and reports the native thread it
// received; the assertion uses the process log rather than supplied proof.
func TestDemoSessionCodexContinueFixture(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TUSKER_STATE_ROOT", filepath.Join(root, "state"))
	installFakeCodexExec(t, root)
	workspace := filepath.Join(root, "workspace")
	if err := ensureDir(workspace); err != nil {
		t.Fatal(err)
	}
	prompt := filepath.Join(root, "prompt.md")
	if err := writeText(prompt, "Continue the standalone task.\n"); err != nil {
		t.Fatal(err)
	}
	start := StartRequest{
		ProjectID: "project-1", RecordID: "APP-T-0001", ItemID: "APP-T-0001", AttemptID: "attempt-1",
		Lane: runLaneExecute, WorkspacePath: workspace, RepoRoot: workspace, PromptPath: prompt,
		RawLogPath: filepath.Join(root, "first.log"), EventSinkPath: filepath.Join(root, "first.events"), StatusPath: filepath.Join(root, "first.status"),
		Command: defaultCodexExecCommand(),
	}
	if _, err := executeRunnerCommand(context.Background(), RunnerCodexExec, runnerExecRequest{
		ProjectID: start.ProjectID, RecordID: start.RecordID, ItemID: start.ItemID, AttemptID: start.AttemptID,
		Lane: start.Lane, WorkspacePath: workspace, RepoRoot: workspace, PromptPath: prompt,
		RawLogPath: start.RawLogPath, EventSinkPath: start.EventSinkPath, StatusPath: start.StatusPath, Command: start.Command,
	}, RunnerCapabilities{StructuredEvents: true, ResumeSession: true, MachineFinalStatus: true}); err != nil {
		t.Fatal(err)
	}
	waitForStatusFile(t, start.StatusPath)
	session := extractSessionRef(start.RawLogPath)
	if session == "" {
		t.Fatal("first detached attempt did not publish native session")
	}
	resumeCommand := codexExecResumeCommand(defaultCodexExecCommand())
	start.AttemptID = "attempt-2"
	start.RawLogPath = filepath.Join(root, "second.log")
	start.EventSinkPath = filepath.Join(root, "second.events")
	start.StatusPath = filepath.Join(root, "second.status")
	start.Command = resumeCommand
	if _, err := runnerWrapperStartChild(context.Background(), runnerWrapperRequest{
		Runner: string(RunnerCodexExec), Start: start,
		Resume: &ResumeRequest{SessionRef: session, Command: resumeCommand},
	}); err != nil {
		t.Fatal(err)
	}
	waitForStatusFile(t, start.StatusPath)
	if got := extractSessionRef(start.RawLogPath); got != session {
		t.Fatalf("native session changed across continuation: %q -> %q", session, got)
	}
	argv, err := readText(filepath.Join(root, "fake-codex-args.log"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(strings.TrimSpace(argv), "\n") != 1 || !strings.Contains(argv, "resume "+session+" -") {
		t.Fatalf("expected exactly two process attempts with native resume: %s", argv)
	}
}
