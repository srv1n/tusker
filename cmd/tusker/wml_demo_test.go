package main

import (
	"testing"
)

func TestDocsOnlyTaskAcceptsCommandProof(t *testing.T) {
	body := "## Verification\n| Covers | Check | Result | Notes |\n| --- | --- | --- | --- |\n" +
		"| A1 | command: ls docs/system/a.md | pass | |\n"
	task := func(owned ...string) Note {
		return Note{Data: map[string]any{"id": "T-1", "proof_required": []any{"focused_test"}, "owned_paths": toAnySlice(owned)}, Body: body}
	}
	docs := task("docs/system/a.md", "docs/system/b.md")
	for _, required := range v7TaskProofRequired(docs) {
		if !v7ProofRequiredClassSatisfied("T-1", required, docs, v7Index{}) {
			t.Fatalf("docs-only task: %s not satisfied by passing command check", required)
		}
	}
	code := task("docs/system/a.md", "cmd/tusker/main.go")
	for _, required := range v7TaskProofRequired(code) {
		if v7ProofRequiredClassSatisfied("T-1", required, code, v7Index{}) {
			t.Fatalf("code task: %s must still require a test command", required)
		}
	}
}

func toAnySlice(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}
