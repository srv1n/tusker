package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAttemptInputSnapshotBoundaryUsesResolvedConfiguration(t *testing.T) {
	root := t.TempDir()
	prompt := filepath.Join(root, "attempt.prompt.md")
	task := filepath.Join(root, "task.md")
	os.WriteFile(prompt, []byte("private prompt never copied"), 0600)
	os.WriteFile(task, []byte("task contract"), 0600)
	req := StartRequest{ProjectID: "project", ItemID: "APP-T-0001", AttemptID: "attempt", WorkingDir: root, RepoRoot: root, PromptPath: prompt, NotePath: task, RunnerProfile: "resolved", RunnerHarness: "fake", RunnerModel: "model-before", RunnerEffort: "high", CommandExecutableFP: "binary-before"}
	calls := 0
	for _, mode := range []string{"start", "resume"} {
		req.AttemptID = mode
		req.PromptPath = filepath.Join(root, mode+".prompt.md")
		os.WriteFile(req.PromptPath, []byte(mode+" prompt"), 0600)
		req.RunnerModel = "model-" + mode
		_, err := withAttemptInputSnapshot(req, mode, Note{}, func() (*StartResult, error) {
			calls++
			data, err := os.ReadFile(attemptSnapshotPath(req.PromptPath))
			if err != nil {
				t.Fatal(err)
			}
			var captured attemptInputSnapshot
			if err := json.Unmarshal(data, &captured); err != nil {
				t.Fatal(err)
			}
			if captured.Mode != mode || captured.Configuration["model"] != req.RunnerModel || captured.Configuration["executable_fingerprint"] != "binary-before" {
				t.Fatalf("wrong boundary configuration: %+v", captured)
			}
			os.WriteFile(filepath.Join(root, "profile.yaml"), []byte("model: later"), 0600)
			os.WriteFile(req.PromptPath, []byte("later prompt"), 0600)
			again, _ := os.ReadFile(attemptSnapshotPath(req.PromptPath))
			if string(again) != string(data) {
				t.Fatal("snapshot changed after provider invocation")
			}
			if captured.Complete || captured.ReplayEligible {
				t.Fatal("metadata-only snapshot claimed complete replay")
			}
			if strings.Contains(string(data), "private prompt never copied") {
				t.Fatal("raw prompt leaked")
			}
			return &StartResult{}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 {
		t.Fatalf("provider calls=%d", calls)
	}
}

func TestAttemptInputSnapshotFailureStillInvokesProviderExactlyOnce(t *testing.T) {
	calls := 0
	req := StartRequest{PromptPath: filepath.Join(t.TempDir(), "absent", "attempt.prompt.md")}
	_, err := withAttemptInputSnapshot(req, "start", Note{}, func() (*StartResult, error) { calls++; return &StartResult{}, nil })
	if err != nil || calls != 1 {
		t.Fatalf("capture failure altered launch: calls=%d err=%v", calls, err)
	}
}

func TestAttemptInputSnapshotBoundedIdentityAndRace(t *testing.T) {
	root := t.TempDir()
	external := filepath.Join(t.TempDir(), "external-instruction.md")
	os.WriteFile(external, []byte("outside git instructions"), 0600)
	remaining := int64(attemptSnapshotTotalLimit)
	id := snapshotFileIdentity("instruction", "external", external, &remaining, nil)
	if id.SHA256 != snapshotDigest([]byte("outside git instructions")) || id.BytesPreserved {
		t.Fatalf("external instruction identity: %+v", id)
	}
	link := filepath.Join(root, "symlink")
	if err := os.Symlink(external, link); err != nil {
		t.Fatal(err)
	}
	huge := filepath.Join(root, "huge")
	os.WriteFile(huge, make([]byte, attemptSnapshotFileLimit+1), 0600)
	for _, path := range []string{link, huge, filepath.Join(root, "missing")} {
		id = snapshotFileIdentity("input", "test", path, &remaining, nil)
		if id.MissingReason == "" || id.SHA256 != "" {
			t.Fatalf("unsafe input accepted: %+v", id)
		}
	}
	race := filepath.Join(root, "race")
	os.WriteFile(race, []byte("before"), 0600)
	id = snapshotFileIdentity("input", "race", race, &remaining, func() { os.WriteFile(race, []byte("after changed size"), 0600) })
	if id.MissingReason != "changed_during_capture" || id.SHA256 != "" {
		t.Fatalf("capture race accepted: %+v", id)
	}
}

func TestAttemptInputSnapshotRelevantUntrackedAndRedaction(t *testing.T) {
	root := t.TempDir()
	// No Git repository is intentional: missing initial state must stay unknown.
	os.WriteFile(filepath.Join(root, "owned.txt"), []byte("SECRET_INPUT_BYTES"), 0600)
	os.WriteFile(filepath.Join(root, "unrelated.txt"), []byte("unrelated"), 0600)
	prompt := filepath.Join(root, "attempt.prompt.md")
	os.WriteFile(prompt, []byte("SECRET_PROMPT_BYTES"), 0600)
	req := StartRequest{WorkingDir: root, RepoRoot: root, PromptPath: prompt, CommandArgv: []string{"--token", "SECRET_ARGUMENT"}}
	s, err := captureAttemptInputSnapshot(req, "start", Note{Data: map[string]any{"owned_paths": []string{"owned.txt"}}})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, id := range s.Inputs {
		if id.Reference == "owned.txt" {
			found = id.SHA256 == snapshotDigest([]byte("SECRET_INPUT_BYTES"))
		}
		if id.Reference == "unrelated.txt" {
			t.Fatal("unrelated untracked input collected")
		}
	}
	if !found {
		t.Fatal("declared untracked input identity absent")
	}
	data, _ := os.ReadFile(attemptSnapshotPath(prompt))
	if strings.Contains(string(data), "SECRET_") {
		t.Fatal("secret input bytes stored")
	}
	if s.RepositoryHead != "" || s.Complete || s.ReplayEligible {
		t.Fatal("missing repository state claimed complete")
	}
	// Existing attempt artifacts are immutable, even if a caller retries capture.
	if _, err := captureAttemptInputSnapshot(req, "resume", Note{}); !os.IsExist(err) {
		t.Fatalf("snapshot overwrite allowed: %v", err)
	}
}

func TestAttemptInputSnapshotRejectsIntermediateSymlinkAndExternalRef(t *testing.T) {
	root := t.TempDir()
	external := t.TempDir()
	secret := filepath.Join(external, "private.md")
	if err := os.WriteFile(secret, []byte("EXTERNAL_SECRET"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	prompt := filepath.Join(root, "attempt.prompt.md")
	os.WriteFile(prompt, []byte("prompt"), 0600)
	req := StartRequest{WorkingDir: root, RepoRoot: root, VaultPath: filepath.Join(root, ".tusker"), PromptPath: prompt}
	note := Note{Data: map[string]any{"owned_paths": []string{"linked/private.md"}, "spec_refs": []string{secret}}}
	captured, err := captureAttemptInputSnapshot(req, "start", note)
	if err != nil {
		t.Fatal(err)
	}
	excluded := 0
	for _, id := range captured.Inputs {
		if id.Kind != "declared_input" && id.Kind != "governing_document" {
			continue
		}
		if id.SHA256 != "" || id.MissingReason != "outside_allowed_input_roots_or_unresolvable" {
			t.Fatalf("external input was read: %+v", id)
		}
		excluded++
	}
	if excluded != 2 {
		t.Fatalf("expected two excluded external inputs, got %d", excluded)
	}
	wire, _ := os.ReadFile(attemptSnapshotPath(prompt))
	if strings.Contains(string(wire), external) || strings.Contains(string(wire), snapshotDigest([]byte("EXTERNAL_SECRET"))) {
		t.Fatal("excluded external path/content identity leaked")
	}
}
