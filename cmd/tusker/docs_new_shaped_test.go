package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tusker/internal/docgraph"
)

// TestDocsNewShapedWritesLintCleanKinds creates one document of every kind in
// a repo with a docs.yaml domain list and lints the result at zero errors.
func TestDocsNewShapedWritesLintCleanKinds(t *testing.T) {
	repoRoot := t.TempDir()
	vault := filepath.Join(repoRoot, ".tusker")
	writeDocsFixture(t, repoRoot, ".tusker/docs.yaml", "domains: [engineering, product]\ntopics: [build, quality, product]\n")
	triage := func(args Args) Args {
		args["vault"], args["read-when"], args["skip-when"] = vault, "Reading fixture.", "Reading elsewhere."
		args["_pos0"] = args["_pos"]
		return args
	}
	cases := []struct {
		args Args
		path string
		want []string
	}{
		{Args{"_pos": "Build cache layout", "domain": "engineering", "topics": "build, quality", "keywords": "warm cache,target"},
			"docs/system/engineering/build-cache-layout.md", []string{"subject: build-cache-layout\n", "topics: [build, quality]\n", "status: current\n", `keywords: ["warm cache", "target"]`, "# Build cache layout\n"}},
		{Args{"_pos": "local-first", "kind": "decision", "domain": "product", "topics": "product", "decided-by": "Sarav"},
			"docs/system/product/local-first.md", []string{"status: accepted\n", "decided_by: \"Sarav\"\n", "created: ", "# Local first\n"}},
		{Args{"_pos": "shared-format", "kind": "proposal", "domain": "engineering", "topics": "build"},
			"docs/system/engineering/shared-format.md", []string{"status: proposed\n"}},
		{Args{"_pos": "findings", "domain": "engineering", "topics": "quality"},
			"docs/system/engineering/findings.md", []string{"subject: engineering-findings\n", "# Engineering findings\n"}},
		{Args{"_pos": "fts-trial", "kind": "evidence", "domain": "engineering", "topics": "quality", "question": "Is it good?", "verdict": "Yes.", "date": "2026-12-01"},
			"docs/system/engineering/fts-trial.md", []string{"status: final\n", "question: \"Is it good?\"\n", "verdict: \"Yes.\"\n", "date: 2026-12-01\n", "raw: []\n", "**Answer.** Yes.\n"}},
	}
	for _, tc := range cases {
		out := captureStdout(t, func() {
			if err := docsNewCmd(triage(tc.args)); err != nil {
				t.Fatalf("docs new %v: %v", tc.args, err)
			}
		})
		raw, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(tc.path)))
		if err != nil {
			t.Fatalf("%s not written (output %q): %v", tc.path, out, err)
		}
		for _, want := range tc.want {
			if !strings.Contains(string(raw), want) {
				t.Fatalf("%s lacks %q:\n%s", tc.path, want, raw)
			}
		}
		if tc.args["kind"] == "evidence" && !strings.Contains(out, "[[fts-trial]] to docs/system/engineering/findings.md") {
			t.Fatalf("evidence output does not name the findings row: %q", out)
		}
	}
	findings := filepath.Join(repoRoot, "docs/system/engineering/findings.md")
	raw, _ := os.ReadFile(findings)
	if err := os.WriteFile(findings, append(raw, []byte("\n| Question | Answer | Evidence |\n|---|---|---|\n| Is it good? | Yes. | [[fts-trial]] |\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := docgraph.LoadConfig(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	report, err := docgraph.Lint(repoRoot, cfg, nil)
	if err != nil || len(report.Errors) != 0 || report.Documents != 5 {
		t.Fatalf("lint after docs new: documents=%d errors=%#v err=%v", report.Documents, report.Errors, err)
	}
}

func TestDocsNewShapedRefusesWhatTheLintWouldFail(t *testing.T) {
	repoRoot := t.TempDir()
	vault := filepath.Join(repoRoot, ".tusker")
	writeDocsFixture(t, repoRoot, ".tusker/docs.yaml", "domains: [engineering]\ntopics: [build, quality]\n")
	base := func(extra Args) Args {
		args := Args{"vault": vault, "read-when": "r", "skip-when": "s", "_pos": "x", "domain": "engineering", "topics": "build"}
		for k, v := range extra {
			args[k] = v
		}
		return args
	}
	for name, tc := range map[string]struct {
		args Args
		code string
	}{
		"unknown domain":      {base(Args{"domain": "billing"}), errorInvalidArg},
		"no domain":           {base(Args{"domain": ""}), errorMissingArg},
		"unknown topic":       {base(Args{"topics": "build,cost"}), errorInvalidArg},
		"no topics":           {base(Args{"topics": ""}), errorMissingArg},
		"decision without by": {base(Args{"kind": "decision"}), errorMissingArg},
		"evidence no verdict": {base(Args{"kind": "evidence", "question": "q"}), errorMissingArg},
		"bad status":          {base(Args{"status": "final"}), errorInvalidArg},
		"legacy index flag":   {base(Args{"index": "true"}), errorInvalidArg},
		"versioned name":      {base(Args{"_pos": "x-v2"}), errorInvalidField},
	} {
		var tuskerErr *TuskerError
		if err := docsNewCmd(tc.args); !errors.As(err, &tuskerErr) || tuskerErr.Code != tc.code {
			t.Fatalf("%s: err = %v, want %s", name, err, tc.code)
		}
	}
	if entries, _ := os.ReadDir(filepath.Join(repoRoot, "docs")); len(entries) != 0 {
		t.Fatalf("refused creates wrote files: %v", entries)
	}
}
