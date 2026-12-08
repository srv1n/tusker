package main

import (
	"fmt"
	"strings"
	"testing"
)

const showTicketTestBody = "# APP-T-0001\n\n## Intent\n\nMake retries back off.\n\n## Acceptance\n\n| ID | Outcome | Proof |\n|---|---|---|\n| A1 | Retries back off | Verification A1 |\n\n## Verification\n\n| Covers | Check | Result | Notes |\n|---|---|---|---|\n| A1 | command: go test ./runner -run Backoff | pass | ok |\n\n## Notes\n\nKeep it small.\n"

func TestShowTicketPrintsTheWholeContractInOrder(t *testing.T) {
	vault := v7DirectTestVault(t)
	writeDirectTaskBody(t, vault, "APP-T-0001", "", map[string]any{"epic": "APP", "priority": "p1", "owned_paths": []any{"runner"}, "spec_refs": []any{".tusker/specs/delivery.md"}}, showTicketTestBody)
	writeDirectTaskBody(t, vault, "APP-T-0002", "", map[string]any{"dependencies": []any{"APP-T-0001:hard"}, "rework_of": "APP-T-0001"}, "## Acceptance\n\n| ID | Outcome |\n|---|---|\n| A1 | x |\n")
	got := captureStdout(t, func() {
		if code, err := showRun(Args{"vault": vault, "_pos0": "APP-T-0001", "_pos": "APP-T-0001"}); err != nil || code != 0 {
			t.Fatalf("show: code=%d err=%v", code, err)
		}
	})
	want := []string{
		"APP-T-0001  backlog", "  p1  Direct APP-T-0001  (epic APP)  [1 row A1, 1 check, 12 lines]\n",
		"## Acceptance", "A1  Retries back off",
		"## Checks", "A1  pass  go test ./runner -run Backoff",
		"Owned: runner",
		"## Intent", "Make retries back off.",
		"Specs: ",
		"## Notes", "Keep it small.",
		"end of ticket: 1 row A1, 1 check",
	}
	at := 0
	for _, line := range want {
		i := strings.Index(got[at:], line)
		if i < 0 {
			t.Fatalf("ticket missing %q after offset %d:\n%s", line, at, got)
		}
		at += i + len(line)
	}
	for _, banned := range []string{"state_rev", "Read next", "Packet:", "Avoid:", "Essence", "Verification A1", "# APP-T-0001\n"} {
		if strings.Contains(got, banned) {
			t.Fatalf("ticket carries %q:\n%s", banned, got)
		}
	}
	// --capsule, --acceptance and --packet agent are the same view.
	for _, flag := range []Args{{"capsule": "true"}, {"acceptance": "true"}, {"packet": "agent"}, {"packet": "true"}} {
		args := Args{"vault": vault, "_pos0": "APP-T-0001", "_pos": "APP-T-0001"}
		for k, v := range flag {
			args[k] = v
		}
		if alias := captureStdout(t, func() { _, _ = showRun(args) }); alias != got {
			t.Fatalf("%v differs from the default view:\n%s", flag, alias)
		}
	}
	both := captureStdout(t, func() {
		if code, err := showRun(Args{"vault": vault, "_pos0": "APP-T-0001", "_pos1": "APP-T-0002", "_pos": "APP-T-0001\nAPP-T-0002"}); err != nil || code != 0 {
			t.Fatalf("show two: code=%d err=%v", code, err)
		}
	})
	if !strings.HasPrefix(both, got+"\nAPP-T-0002  ") || !strings.Contains(both, "Depends on: APP-T-0001 hard (backlog)") || !strings.Contains(both, "Rework of: APP-T-0001") {
		t.Fatalf("two IDs did not print both tickets:\n%s", both)
	}
	verification := captureStdout(t, func() {
		_, _ = showRun(Args{"vault": vault, "_pos0": "APP-T-0001", "_pos": "APP-T-0001", "verification": "true"})
	})
	if !strings.Contains(verification, "A1  pass  go test ./runner -run Backoff") {
		t.Fatalf("--verification lost the Verification table:\n%s", verification)
	}
}

func TestShowTicketCapsLongBodiesWithTheSectionCommand(t *testing.T) {
	var body strings.Builder
	body.WriteString("## Acceptance\n\n| ID | Outcome |\n|---|---|\n| A1 | done |\n\n## Background\n\n")
	for i := 0; i < 50; i++ {
		fmt.Fprintf(&body, "background line %d\n", i)
	}
	body.WriteString("\n## Change\n\n### Step one\n\n")
	for i := 0; i < 50; i++ {
		fmt.Fprintf(&body, "change line %d\n", i)
	}
	note := Note{Data: map[string]any{"id": "APP-T-0009", "kind": "task", "status": "ready", "title": "Long"}, Body: body.String()}
	view := renderTicket(note, "", v7Index{})
	lines := strings.Split(strings.TrimSuffix(view, "\n"), "\n")
	if len(lines) > showTicketLineBudget {
		t.Fatalf("view has %d lines, budget %d", len(lines), showTicketLineBudget)
	}
	if !strings.Contains(view, "A1  done") || !strings.Contains(view, "background line 49") {
		t.Fatalf("view lost acceptance or a section that fits:\n%s", view)
	}
	if !strings.Contains(lines[0], "[1 row A1, 0 checks, ") || !strings.Contains(lines[0], " of ") || strings.Contains(view, "end of ticket") {
		t.Fatalf("a cut view must say how big the ticket is and carry no end marker: %q", lines[0])
	}
	footer := lines[len(lines)-1]
	if !strings.HasPrefix(footer, "+") || !strings.Contains(footer, `tusker show APP-T-0009 --section "Change"`) {
		t.Fatalf("cut did not end with the section command: %q", footer)
	}
	section, ok := ticketSectionByHeading(note.Body, "Change")
	if !ok || !strings.Contains(strings.Join(section.Lines, "\n"), "### Step one\nchange line 0") || len(section.Lines) != 51 {
		t.Fatalf("--section lost its subsections: %v %#v", ok, section.Lines)
	}
}
