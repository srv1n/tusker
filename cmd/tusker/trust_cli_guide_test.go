package main

import (
	"os"
	"strings"
	"testing"
)

func TestTrustCliGuideUsesExecutorRecordedCommandProof(t *testing.T) {
	help := captureStdout(t, printVerifyHelp)
	newHelp := captureStdout(t, printNewHelp)
	if strings.Contains(help, `--check "go test`) || !strings.Contains(help, `--check "command: <cmd>"`) || !strings.Contains(help, "Command rows must be pending") {
		t.Fatalf("v7 help advertises a forgeable command-proof route:\n%s", help)
	}

	guide, err := os.ReadFile("../../.agents/skills/tusker/references/TRACK.md")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(guide), `--check "command: go test ./..." --result pass`) || !strings.Contains(string(guide), "Record results through execution or explicit evidence import") {
		t.Fatalf("tracker guide does not preserve the executor boundary:\n%s", guide)
	}
	if !strings.Contains(newHelp, "--owned-paths <csv>") || !strings.Contains(newHelp, "--generated-outputs <csv>") ||
		!strings.Contains(string(guide), "--owned-paths") || !strings.Contains(string(guide), "--generated-outputs") {
		t.Fatalf("shipped guide does not expose single-task source scope:\n%s", help)
	}
	onboarding, err := os.ReadFile("../../.agents/skills/tusker/references/REPO_ONBOARDING.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"tusker init --yes",
		"tusker new doc auth --kind proposal",
		"tusker list docs --unbuilt",
	} {
		if !strings.Contains(string(onboarding), want) {
			t.Fatalf("onboarding omits actionable downstream remedy %q", want)
		}
	}
}
