package main

import (
	"strings"
	"testing"
)

func listTestRecord(id, kind, status, priority, title string) listRecord {
	return listRecord{Note: Note{Data: map[string]any{"id": id, "type": kind, "status": status, "priority": priority, "title": title}}}
}

func TestListRowsAreSingleSpacedWithFullTitles(t *testing.T) {
	long := "A very long task title that the old table cut at thirty characters and then some"
	out := renderListRows([]listRecord{listTestRecord("ACR-T-0001", "task", "ready", "p1", long)}, nil, Args{})
	if out != "ACR-T-0001 ready p1 "+long+"\n" {
		t.Fatalf("task row = %q", out)
	}
	epic := renderListRows([]listRecord{listTestRecord("ACR", "epic", "ready", "", "Epic title")}, map[string]map[string]int{scopedEpicKey("", "ACR"): {"open": 3, "done": 5}}, Args{})
	if epic != "ACR 3 open/5 done Epic title\n" {
		t.Fatalf("epic row = %q", epic)
	}
}

func TestListMoreFooterNamesWhatIsLeftOut(t *testing.T) {
	cut := []listRecord{listTestRecord("A", "task", "ready", "p2", "x"), listTestRecord("B", "task", "ready", "p2", "y"), listTestRecord("C", "task", "review", "p2", "z")}
	got := listMoreFooter(cut, map[string]int{"backlog": 291, "idea": 12}, true)
	if got != "+1 review, 2 ready, 291 backlog, 12 idea: --status <s> --limit <n>" {
		t.Fatalf("footer = %q", got)
	}
	if listMoreFooter(nil, nil, true) != "" || !strings.HasSuffix(listMoreFooter(cut, nil, false), ": --limit <n>") {
		t.Fatal("empty footer must be blank; a plain cut names only --limit")
	}
}

func TestListDocsIsGone(t *testing.T) {
	err := listCmd(Args{"_pos": "docs", "_pos0": "docs"})
	if err == nil || !strings.Contains(errorToIssue(err).Hint, "tusker docs tree") {
		t.Fatalf("list docs must point to docs tree, got %v", err)
	}
}
