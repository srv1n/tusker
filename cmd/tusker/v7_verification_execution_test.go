package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func acceptPendingCommand(t *testing.T, vault, id, command string) {
	t.Helper()
	repo := v7RepoRoot(vault)
	if !v7GitRepo(repo) {
		runGit(t, "-C", repo, "init", "-q")
	}
	if err := verifyV7AddCmd(Args{"vault": vault, "quiet": "true", "_pos1": id, "by": "agent:worker", "covers": "A1", "check": "command: " + command, "result": "pending", "note": "Gate will observe this."}); err != nil {
		t.Fatal(err)
	}
}

func acceptVerificationManifest(t *testing.T, vault, id string) string {
	t.Helper()
	note, err := resolveV7Note(vault, id, "task")
	if err != nil {
		t.Fatal(err)
	}
	digest, pending := v7VerificationManifest(note.Data, parseV7VerificationRows(note.Body))
	if len(pending) == 0 {
		t.Fatal("expected pending command manifest")
	}
	return digest
}

func TestReviewRequestAllowsPendingCommandRows(t *testing.T) {
	vault, id := acceptTestVaultWithTask(t)
	acceptPendingCommand(t, vault, id, "python3 -m unittest discover -s .")
	if err := requestV7ReviewAfterHandoff(vault, id, Args{"vault": vault, "quiet": "true", "local": "true", "by": "agent:worker"}); err != nil {
		t.Fatalf("pending command row blocked review request: %v", err)
	}
	if got := stringField(acceptTestTaskData(t, vault, id), "status"); got != "review" {
		t.Fatalf("review request did not move task to review: %s", got)
	}
}

func TestCloseExecutesCommandRows(t *testing.T) {
	slowTest(t)
	vault, id := acceptTestVaultWithTask(t)
	acceptPendingCommand(t, vault, id, "python3 -m unittest discover -s .")
	if err := statusV7Cmd(Args{"vault": vault, "quiet": "true", "id": id, "status": "review", "by": "agent:worker", "local": "true"}); err != nil {
		t.Fatalf("move task to review: %v", err)
	}
	if err := closeV7Cmd(Args{"vault": vault, "quiet": "true", "id": id, "by": "reviewer:agent", "local": "true", "confirm": acceptVerificationManifest(t, vault, id)}); err != nil {
		t.Fatalf("close pending command row: %v", err)
	}
	if got := stringField(acceptTestTaskData(t, vault, id), "status"); got != "done" {
		t.Fatalf("close did not execute and accept command row: %s", got)
	}
}

func TestVerifyAddCannotForgeCommandExecutionResult(t *testing.T) {
	vault, id := acceptTestVaultWithTask(t)
	path := filepath.Join(vault, "work", "tasks", id+".md")
	before := mustBody(t, path)
	for _, result := range []string{"pass", "fail"} {
		err := verifyV7AddCmd(Args{"vault": vault, "quiet": "true", "_pos1": id, "by": "agent:worker", "covers": "A1", "check": "command: python3 -m unittest discover -s .", "result": result, "note": "claimed"})
		if err == nil || !strings.Contains(err.Error(), "must be pending") {
			t.Fatalf("public verify add accepted forged %s result: %v", result, err)
		}
	}
	if after := mustBody(t, path); after != before {
		t.Fatal("rejected forged rows mutated task")
	}
}

func TestFilteredGoTestEvidenceRejectsSpoofAndUnsupportedSelectors(t *testing.T) {
	slowTest(t)
	repo := t.TempDir()
	if err := writeText(filepath.Join(repo, "go.mod"), "module fixture\n\ngo 1.22\n"); err != nil {
		t.Fatal(err)
	}
	if err := writeText(filepath.Join(repo, "proof_test.go"), "package fixture\nimport \"testing\"\nfunc TestExists(t *testing.T) {}\n"); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name        string
		command     string
		wantError   string
		wantMatches int
	}{
		{
			name:        "compound shell cannot spoof zero match",
			command:     "printf '=== RUN TestExists\\n'; go test ./... -run '^DefinitelyNoSuchTest$' -count=1 -v",
			wantError:   "unsupported selector runner or shell syntax",
			wantMatches: 0,
		},
		{
			name:        "trusted go test json rejects zero match",
			command:     "go test ./... -run '^DefinitelyNoSuchTest$' -count=1 -v",
			wantError:   "no matched-test evidence",
			wantMatches: 0,
		},
		{
			name:        "trusted go test json counts a real match",
			command:     "go test ./... -run '^TestExists$' -count=1 -v",
			wantMatches: 1,
		},
		{
			name:        "unsupported selector runner fails closed",
			command:     "python3 -m unittest discover -s . -k DefinitelyNoSuchTest",
			wantError:   "unsupported selector runner or shell syntax",
			wantMatches: 0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			observation, err := runV7VerificationCommand(repo, tc.command, 30*time.Second, nil)
			if tc.wantError == "" {
				if err != nil {
					t.Fatalf("matched command failed: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("error=%v, want %q", err, tc.wantError)
			}
			if observation.MatchCount != tc.wantMatches {
				t.Fatalf("match count=%d, want %d", observation.MatchCount, tc.wantMatches)
			}
		})
	}
}

func TestV7CargoFilteredTestEvidence(t *testing.T) {
	for _, command := range []string{"cargo test -q -p alpha label_is_name", "cargo test label_is_name -- --exact"} {
		if _, ok := v7SupportedFilteredTestArgs(command); !ok {
			t.Errorf("%q refused", command)
		}
	}
	for _, command := range []string{"cargo test label -- --nocapture", "cargo test label -- --show-output", "echo 'test result: ok. 1 passed;'; cargo test label"} {
		if _, ok := v7SupportedFilteredTestArgs(command); ok {
			t.Errorf("%q accepted", command)
		}
	}
	output := "running 1 test\n.\ntest result: ok. 1 passed; 0 failed; 0 ignored; 0 measured; 4 filtered out; finished in 0.00s\n\nrunning 0 tests\n\ntest result: ok. 0 passed; 0 failed; 0 ignored; 0 measured; 0 filtered out; finished in 0.00s\n"
	if count, ok := v7FilteredTestMatchCount("cargo test -q -p alpha label_is_name", output); !ok || count != 1 {
		t.Fatalf("count=%d ok=%v, want 1 true", count, ok)
	}
	if count, ok := v7CargoTestMatchCount("running 0 tests\ntest result: ok. 0 passed; 0 failed; 0 ignored; 0 measured; 5 filtered out\n"); !ok || count != 0 {
		t.Fatalf("zero-match count=%d ok=%v", count, ok)
	}
	if _, ok := v7CargoTestMatchCount("error: could not compile"); ok {
		t.Fatal("output without a summary was trusted")
	}
}
