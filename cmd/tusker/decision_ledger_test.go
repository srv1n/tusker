package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidateUnbuiltDecisions(t *testing.T) {
	head := "---\nread_when: \"Reading fixture.\"\nskip_when: \"Reading elsewhere.\"\n"
	decision := func(status, conformance, body string) string {
		return head + "subject: choice\nkind: decision\ndecides_for: docs/system/00-overview.md\nstatus: " + status + "\ncode_conformance: " + conformance + "\ncreated: 2026-01-01\n---\n# Choice\n" + body
	}
	task := func(status string, refs ...any) Note {
		return Note{Data: map[string]any{"kind": "task", "id": "ABC-T-0001", "status": status, "spec_refs": refs}}
	}
	cases := []struct {
		name, doc string
		notes     []Note
		wantFail  bool
	}{
		{"owned via spec_refs", decision("accepted", "drift", ""), []Note{task("open", "docs/system/choice.md")}, false},
		{"owned via work streams", decision("accepted", "drift", "## Work streams\n- ABC-T-0001\n"), []Note{task("open")}, false},
		{"owner task done", decision("accepted", "drift", ""), []Note{task("done", "docs/system/choice.md")}, true},
		{"superseded decision", decision("superseded", "drift", ""), nil, false},
		{"partial unowned", decision("accepted", "partial", ""), nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repoRoot := t.TempDir()
			vault := filepath.Join(repoRoot, ".tusker")
			if err := os.MkdirAll(vault, 0o755); err != nil {
				t.Fatal(err)
			}
			writeDocsFixture(t, repoRoot, "docs/system/00-overview.md", head+"subject: overview\nstatus: canonical\ncode_conformance: not_applicable\n---\n# Overview\n")
			writeDocsFixture(t, repoRoot, "docs/system/choice.md", tc.doc)
			issues := validateUnbuiltDecisions(vault, tc.notes)
			if failed := len(issues) > 0; failed != tc.wantFail {
				t.Fatalf("issues = %#v, want fail %v", issues, tc.wantFail)
			}
			if tc.wantFail && issues[0].Code != "DECISION_UNBUILT_UNOWNED" {
				t.Fatalf("code = %s: %s", issues[0].Code, issues[0].Message)
			}
		})
	}
}
