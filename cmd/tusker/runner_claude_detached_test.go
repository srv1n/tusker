package main

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func claudeArgValue(argv []string, flag string) string {
	for i, arg := range argv {
		if arg == flag && i+1 < len(argv) {
			return argv[i+1]
		}
	}
	return ""
}

func TestClaudeLaunchArgvStartResumeParity(t *testing.T) {
	id := uuid.NewString()
	base := []string{"/fake/claude", "-p", "--replay-user-messages"}
	projection := workerMCPProjection{claudeConfig: "/tmp/mcp.json", claudeSettings: "/tmp/settings.json"}
	start := appendClaudeMCP(claudeSessionArgv(base, id, nil), projection)
	resume := appendClaudeMCP(claudeSessionArgv(base, "", &ResumeRequest{SessionRef: id}), projection)
	for _, flag := range []string{"--mcp-config", "--settings"} {
		if claudeArgValue(start, flag) == "" || claudeArgValue(start, flag) != claudeArgValue(resume, flag) {
			t.Fatalf("%s differs: start=%v resume=%v", flag, start, resume)
		}
	}
	if claudeArgValue(start, "--session-id") != id || claudeArgValue(resume, "--resume") != id || claudeArgValue(resume, "--session-id") != "" || slices.Contains(resume, "--bare") {
		t.Fatalf("session flags: start=%v resume=%v", start, resume)
	}
}

func TestClaudeRejectsCommandStringBeforeCreatingLogs(t *testing.T) {
	dir := t.TempDir()
	req, err := runnerWrapperRequestForTest(dir)
	if err != nil {
		t.Fatal(err)
	}
	req.Start.Command = "claude -p"
	if _, err := startLiveClaude(context.Background(), req.Start, nil); err == nil || !strings.Contains(err.Error(), "dispatch must supply a prepared argv") {
		t.Fatalf("missing prepared argv error = %v", err)
	}
	if fileExists(req.Start.RawLogPath) {
		t.Fatal("raw log created before prepared argv validation")
	}
}
