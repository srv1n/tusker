package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func feedbackPublicRun(t *testing.T, argv ...string) (string, int, error) {
	t.Helper()
	var code int
	var err error
	output := captureStdout(t, func() {
		command, args := parseCLI(append([]string{"tusker"}, argv...))
		code, err = runInner(command, args)
	})
	return output, code, err
}

func feedbackPublicSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			files[path] = string(data)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestFeedbackPublicCommandsCandidates(t *testing.T) {
	root := t.TempDir()
	alpha, beta := filepath.Join(root, "alpha"), filepath.Join(root, "beta")
	for i, repo := range []string{alpha, alpha, beta} {
		writeFeedbackCanonFixtureNote(t, filepath.Join(repo, ".tusker"), fmt.Sprintf("2026-05-0%d", i+1), "codex", fmt.Sprintf("note-%d", i), feedbackCanonFixtureFriction(), "Keep task notes concise.")
	}
	before := feedbackPublicSnapshot(t, root)
	cases := []struct {
		name, repos, threshold, since string
		count                         int
	}{
		{"default across repositories", alpha + "," + beta, "", "", 1},
		{"below default", alpha, "", "", 0},
		{"explicit threshold", alpha, "2", "", 1},
		{"above threshold", alpha + "," + beta, "4", "", 0},
		{"same repository repeated", alpha + "," + alpha, "3", "", 0},
		{"date excludes notes", alpha + "," + beta, "", "2026-05-04", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"feedback", "candidates", "--repo", tc.repos, "--json"}
			if tc.threshold != "" {
				args = append(args, "--threshold", tc.threshold)
			}
			if tc.since != "" {
				args = append(args, "--since", tc.since)
			}
			out, code, err := feedbackPublicRun(t, args...)
			if code != 0 || err != nil {
				t.Fatalf("code=%d err=%v output=%s", code, err, out)
			}
			var result struct {
				OK         bool
				Count      int
				Threshold  int
				Candidates []struct {
					RecurrenceCount int `json:"recurrence_count"`
				}
			}
			if err := json.Unmarshal([]byte(out), &result); err != nil {
				t.Fatal(err)
			}
			if !result.OK || result.Count != tc.count || len(result.Candidates) != tc.count {
				t.Fatalf("unexpected output: %s", out)
			}
			if tc.threshold == "" && result.Threshold != 3 {
				t.Fatalf("default changed: %s", out)
			}
			if tc.count == 1 {
				want := 3
				if tc.repos == alpha {
					want = 2
				}
				if result.Candidates[0].RecurrenceCount != want {
					t.Fatalf("wrong distinct source count: %s", out)
				}
			}
		})
	}
	out, code, err := feedbackPublicRun(t, "feedback", "candidates", "--repo", alpha+","+beta)
	if code != 0 || err != nil {
		t.Fatalf("code=%d err=%v", code, err)
	}
	for _, want := range []string{"Threshold: 3 distinct notes", "Candidates: 1", "alpha:feedback/agents/", "beta:feedback/agents/"} {
		assertContainsIndexTest(t, out, want)
	}
	if after := feedbackPublicSnapshot(t, root); !reflect.DeepEqual(before, after) {
		t.Fatal("candidate reads changed repository files")
	}
}

func TestFeedbackPublicCommandsInvalidArguments(t *testing.T) {
	repo := t.TempDir()
	writeFeedbackCanonFixtureNote(t, filepath.Join(repo, ".tusker"), "2026-05-01", "codex", "note", feedbackCanonFixtureFriction(), "Keep task notes concise.")
	for _, args := range [][]string{{"--since", "yesterday"}, {"--threshold", ""}, {"--threshold", "0"}, {"--threshold", "-1"}, {"--threshold", "lots"}, {"--threshold", "1.5"}, {"--threshold", "999999999999999999999"}} {
		_, _, err := feedbackPublicRun(t, append([]string{"feedback", "candidates", "--repo", repo}, args...)...)
		if err == nil || errorToIssue(err).Code != errorInvalidArg {
			t.Fatalf("%v: expected structured invalid argument, got %v", args, err)
		}
	}
}

func TestFeedbackPublicCommandsHelp(t *testing.T) {
	for _, argv := range [][]string{{"help", "--all"}, {"help", "feedback"}, {"feedback", "--help"}, {"feedback", "candidates", "--help"}, {"help", "feedback", "candidates"}} {
		out, code, err := feedbackPublicRun(t, argv...)
		if code != 0 || err != nil {
			t.Fatalf("%v: code=%d err=%v", argv, code, err)
		}
		names := []string{"add", "digest", "candidates"}
		if argv[len(argv)-1] == "candidates" || argv[len(argv)-1] == "--help" && len(argv) == 3 {
			names = []string{"candidates"}
		}
		for _, name := range names {
			assertContainsIndexTest(t, out, "tusker feedback "+name)
		}
		for _, name := range []string{"signals", "review", "promote"} {
			if strings.Contains(out, "tusker feedback "+name) {
				t.Fatalf("%v advertises unsupported %s", argv, name)
			}
		}
	}
	for _, name := range []string{"add", "digest", "candidates"} {
		if c := lookupCommand("feedback " + name); c == nil || c.Run == nil {
			t.Fatalf("missing public handler: %s", name)
		}
	}
	for _, name := range []string{"signals", "review", "promote", "bogus"} {
		_, code, err := feedbackPublicRun(t, "feedback", name, "--json")
		if code == 0 && err == nil {
			t.Fatalf("unsupported command %s succeeded", name)
		}
	}
}

func TestFeedbackPublicCommandsAddAndDigest(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".tusker", "feedback", "agents"), 0755); err != nil {
		t.Fatal(err)
	}
	add := []string{"feedback", "add", "--repo", repo, "--date", "2026-05-01", "--actor", "tester", "--slug", "routing", "--context", "Reviewing command help", "--friction", "Supported candidate command is rejected", "--product-idea", "Expose the existing candidate command", "--impact", "Avoid repeated failed commands", "--related", "tusker feedback", "--dedupe-key", "candidate-routing", "--json"}
	out, code, err := feedbackPublicRun(t, add...)
	if code != 0 || err != nil {
		t.Fatalf("add code=%d err=%v output=%s", code, err, out)
	}
	if _, err := os.Stat(filepath.Join(repo, ".tusker", "feedback", "agents", "2026-05-01-tester-routing.md")); err != nil {
		t.Fatal(err)
	}
	_, _, err = feedbackPublicRun(t, add...)
	if err == nil {
		t.Fatal("duplicate feedback accepted")
	}
	before := feedbackPublicSnapshot(t, repo)
	out, code, err = feedbackPublicRun(t, "feedback", "digest", "--repo", repo, "--since", "2026-05-01", "--json")
	if code != 0 || err != nil {
		t.Fatalf("digest code=%d err=%v output=%s", code, err, out)
	}
	var summary struct {
		OK     bool `json:"ok"`
		Counts struct {
			Notes      int `json:"notes"`
			Actionable int `json:"actionable"`
			Flagged    int `json:"flagged"`
		} `json:"counts"`
		OutputPath *string `json:"output_path"`
	}
	if err := json.Unmarshal([]byte(out), &summary); err != nil {
		t.Fatal(err)
	}
	if !summary.OK || summary.Counts.Notes != 1 || summary.Counts.Actionable != 1 || summary.Counts.Flagged != 0 || summary.OutputPath != nil {
		t.Fatalf("unexpected digest summary: %s", out)
	}
	out, code, err = feedbackPublicRun(t, "feedback", "digest", "--repo", repo, "--since", "2026-05-01")
	if code != 0 || err != nil {
		t.Fatalf("text digest code=%d err=%v output=%s", code, err, out)
	}
	assertContainsIndexTest(t, out, "Supported candidate command is rejected")
	if !reflect.DeepEqual(before, feedbackPublicSnapshot(t, repo)) {
		t.Fatal("digest without --write changed files")
	}
}
