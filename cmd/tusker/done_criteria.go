package main

import (
	"fmt"
	"strings"
)

const (
	doneCriteriaMaxRows = 20
	doneCriteriaTextMax = 100
)

// thinCriteriaBlock lists each acceptance row with its proof state, so the
// agent that closes a task reads the criteria once more at the moment of
// completion, whatever it saw (or skipped) when it started. A row nothing
// proves stays visible as UNPROVEN. It informs; it never blocks.
func thinCriteriaBlock(body string, unproven []string) string {
	open := map[string]bool{}
	for _, entry := range unproven {
		id, _, _ := strings.Cut(entry, " ")
		open[id] = true
	}
	lines := ticketAcceptanceLines(body)
	var out []string
	for _, id := range v7AcceptanceIDs(body) {
		text := ""
		for _, line := range lines {
			if rest, ok := strings.CutPrefix(line, id+"  "); ok {
				text = strings.TrimSpace(rest)
				break
			}
		}
		if r := []rune(text); len(r) > doneCriteriaTextMax {
			text = string(r[:doneCriteriaTextMax-1]) + "…"
		}
		state := "pass    "
		if open[id] {
			state = "UNPROVEN"
		}
		out = append(out, fmt.Sprintf("  %-5s %s  %s", id, state, text))
	}
	if len(out) > doneCriteriaMaxRows {
		more := len(out) - doneCriteriaMaxRows
		out = append(out[:doneCriteriaMaxRows], fmt.Sprintf("  +%d more rows: tusker show <ID> --section Acceptance", more))
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, "\n") + "\n"
}
