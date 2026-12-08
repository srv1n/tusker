package main

import (
	"fmt"
	"strings"
)

// showTicketLineBudget caps a ticket view. Acceptance, checks, ownership,
// dependencies and Intent always print; the remaining body sections share
// what is left, and a cut ends with the exact command that prints the rest,
// so `head` on this view never hides the contract.
const showTicketLineBudget = 80

type ticketSection struct {
	Heading string
	Lines   []string
}

// renderTicket is the one view of a record: a header line, then for tasks the
// acceptance rows, checks with their last result, owned paths, dependencies,
// gates, Intent and spec refs, then the other body sections, capped.
func renderTicket(note Note, vaultPath string, idx v7Index) string {
	note = v7LiveTaskNote(vaultPath, note, idx)
	id := stringField(note.Data, "id")
	isTask := noteDisplayKind(note.Data) == "task"
	out := []string{ticketHeaderLine(note)}
	sections := ticketBodySections(note.Body)
	// A leading "# ID · title" repeats the header line.
	if len(sections) > 0 && sections[0].Heading == "" && len(sections[0].Lines) > 0 && strings.HasPrefix(sections[0].Lines[0], "# ") && strings.Contains(sections[0].Lines[0], id) {
		sections[0].Lines = sections[0].Lines[1:]
	}
	skip := map[string]bool{}
	if isTask {
		skip["acceptance"], skip["verification"], skip["intent"] = true, true, true
		out = append(out, ticketTaskLines(note, vaultPath, idx, sections)...)
	} else if summary := strings.TrimSpace(stringField(note.Data, "summary")); summary != "" {
		out = append(out, summary)
	}
	var rest []ticketSection
	for _, section := range sections {
		if !skip[strings.ToLower(section.Heading)] && len(section.Lines) > 0 {
			rest = append(rest, section)
		}
	}
	total := len(out)
	for _, section := range rest {
		total += len(section.Lines)
		if section.Heading != "" {
			total++
		}
	}
	// One line is kept for the end marker of an uncut view.
	budget := showTicketLineBudget - len(out) - 1
	if budget < 15 {
		budget = 15
	}
	cut := false
	for i, section := range rest {
		block := section.Lines
		if section.Heading != "" {
			block = append([]string{"## " + section.Heading}, block...)
		}
		if len(block) <= budget {
			out = append(out, block...)
			budget -= len(block)
			continue
		}
		shown := 0
		if budget >= 3 {
			shown = budget - 1
			out = append(out, block[:shown]...)
		}
		remaining := len(block) - shown
		var later []string
		for _, next := range rest[i+1:] {
			remaining += len(next.Lines) + 1
			later = append(later, fmt.Sprintf("%q", next.Heading))
		}
		footer := fmt.Sprintf("+%d lines: tusker show %s --section %q", remaining, id, firstNonEmpty(section.Heading, "Preamble"))
		if len(later) > 0 {
			footer += " (then " + strings.Join(later, ", ") + ")"
		}
		out = append(out, footer)
		cut = true
		break
	}
	if isTask {
		out[0] += ticketSizeSuffix(note.Body, len(out), total, cut)
		if !cut {
			out = append(out, ticketEndLine(note.Body))
		}
	}
	return strings.Join(out, "\n") + "\n"
}

// ticketSizeSuffix ends the header line with how big the ticket is, so a view
// piped through head or tail still shows how many rows and checks it holds.
func ticketSizeSuffix(body string, shown, total int, cut bool) string {
	lines := fmt.Sprintf("%d lines", total+1) // the end marker is the last
	if cut {
		lines = fmt.Sprintf("%d of %d lines", shown, total)
	}
	n := len(parseV7VerificationRows(body))
	return fmt.Sprintf("  [%s, %d check%s, %s]", ticketRowsPhrase(body), n, plural(n), lines)
}

// ticketRowsPhrase is "10 rows A1-A10", or "no acceptance rows".
func ticketRowsPhrase(body string) string {
	ids := v7AcceptanceIDs(body)
	switch len(ids) {
	case 0:
		return "no acceptance rows"
	case 1:
		return "1 row " + ids[0]
	}
	return fmt.Sprintf("%d rows %s-%s", len(ids), ids[0], ids[len(ids)-1])
}

// ticketEndLine closes an uncut view. A view without it, or without the "+N
// lines" footer, was cut off by whatever read it.
func ticketEndLine(body string) string {
	n := len(parseV7VerificationRows(body))
	return fmt.Sprintf("end of ticket: %s, %d check%s", ticketRowsPhrase(body), n, plural(n))
}

func ticketHeaderLine(note Note) string {
	status := stringField(note.Data, "status")
	if readiness := stringField(note.Data, "readiness"); readiness != "" && readiness != status && status != "done" {
		status += "/" + readiness
	}
	fields := []string{stringField(note.Data, "id")}
	if kind := noteDisplayKind(note.Data); kind != "task" {
		fields = append(fields, kind)
	}
	fields = append(fields, status)
	if priority := stringField(note.Data, "priority"); priority != "" {
		fields = append(fields, priority)
	}
	fields = append(fields, stringField(note.Data, "title"))
	if epic := wikiTarget(note.Data["epic"]); epic != "" {
		fields = append(fields, "(epic "+epic+")")
	}
	return strings.Join(fields, "  ")
}

func ticketTaskLines(note Note, vaultPath string, idx v7Index, sections []ticketSection) []string {
	var out []string
	if acceptance := ticketAcceptanceLines(note.Body); len(acceptance) > 0 {
		out = append(out, "## Acceptance")
		out = append(out, acceptance...)
	}
	if checks := ticketCheckLines(note.Body); len(checks) > 0 {
		out = append(out, "## Checks")
		out = append(out, checks...)
	}
	if owned := normalizeList(note.Data["owned_paths"]); len(owned) > 0 {
		out = append(out, "Owned: "+strings.Join(owned, ", "))
	}
	if reason := stringField(note.Data, "park_reason"); reason != "" {
		by := strings.TrimSpace(stringField(note.Data, "parked_by") + " " + shortDate(stringField(note.Data, "parked_at")))
		out = append(out, "Parked: "+reason+" ("+fallback(by, "unknown")+"; `tusker unpark "+stringField(note.Data, "id")+"` resumes it)")
	}
	if owner := stringField(note.Data, "owner"); owner != "" {
		out = append(out, "Owner: "+owner)
	}
	var deps []string
	for _, raw := range normalizeList(note.Data["dependencies"]) {
		edge := parseV7DependencyEdge(raw)
		state := "missing"
		if dep, ok := idx.Tasks[edge.ID]; ok {
			state = stringField(dep.Data, "status")
		} else if dep, ok := idx.archivedTask(edge.ID); ok {
			state = stringField(dep.Data, "status") + ", archived"
		}
		deps = append(deps, fmt.Sprintf("%s %s (%s)", edge.ID, fallback(edge.Hardness, v7DependencyHardnessHard), state))
	}
	if len(deps) > 0 {
		out = append(out, "Depends on: "+strings.Join(deps, ", "))
	}
	var gates []string
	for _, gateID := range normalizeList(note.Data["gates"]) {
		gateID = wikiTarget(gateID)
		state := "missing"
		if gate, ok := idx.Gates[gateID]; ok {
			state = stringField(gate.Data, "status")
		}
		gates = append(gates, fmt.Sprintf("%s (%s)", gateID, state))
	}
	if len(gates) > 0 {
		out = append(out, "Gates: "+strings.Join(gates, ", "))
	}
	if rework := wikiTarget(note.Data["rework_of"]); rework != "" {
		out = append(out, "Rework of: "+rework)
	}
	out = append(out, v7TaskAttemptRuntimeLinesFromIndex(idx, note)...)
	if by := stringField(note.Data, "closed_by"); by != "" {
		closed := "Closed by " + by
		if commit := stringField(note.Data, "closed_commit"); commit != "" {
			closed += " at " + shortHash(commit)
		}
		out = append(out, closed)
	}
	for _, section := range sections {
		if strings.EqualFold(section.Heading, "Intent") && len(section.Lines) > 0 {
			out = append(out, "## Intent")
			out = append(out, section.Lines...)
		}
	}
	if refs := normalizeList(note.Data["spec_refs"]); len(refs) > 0 {
		out = append(out, "Specs: "+strings.Join(v7SpecRefDisplayTargets(vaultPath, refs), ", "))
	}
	return out
}

// ticketAcceptanceLines prints each acceptance table row as `A1 outcome`;
// prose and bullets pass through.
func ticketAcceptanceLines(body string) []string {
	var out []string
	for _, line := range ticketSectionLines(body, "Acceptance") {
		if !strings.HasPrefix(line, "|") {
			out = append(out, line)
			continue
		}
		cells := v7MarkdownTableCells(line)
		if len(cells) == 0 || strings.EqualFold(cells[0], "id") || strings.Trim(cells[0], "-: ") == "" {
			continue
		}
		var parts []string
		for _, cell := range cells[1:] {
			// A Proof cell that only points at its Verification row repeats the Checks.
			if cell = strings.TrimSpace(cell); cell != "" && cell != "-" && !strings.EqualFold(cell, "Verification "+cells[0]) {
				parts = append(parts, cell)
			}
		}
		out = append(out, strings.TrimSpace(cells[0]+"  "+strings.Join(parts, " · ")))
	}
	return out
}

// ticketCheckLines prints one line per Verification row: what it covers, the
// last result, then the check. Notes appear only for a failed or blocked row.
func ticketCheckLines(body string) []string {
	var out []string
	for _, row := range parseV7VerificationRows(body) {
		check := strings.TrimSpace(row.Check)
		if command, ok := strings.CutPrefix(check, "command:"); ok {
			check = strings.TrimSpace(command)
		}
		line := fmt.Sprintf("%s  %s  %s", row.CoverText, row.Result, check)
		if row.BlockedBy != "" {
			line += "  (blocked by " + row.BlockedBy + ")"
		}
		if (row.Result == "fail" || row.Result == "blocked") && row.Notes != "" && row.Notes != "-" {
			line += "  — " + row.Notes
		}
		out = append(out, line)
	}
	for _, line := range ticketSectionLines(body, "Verification") {
		if !strings.HasPrefix(line, "|") {
			out = append(out, line)
		}
	}
	return out
}

func ticketSectionLines(body, heading string) []string {
	for _, section := range ticketBodySections(body) {
		if strings.EqualFold(section.Heading, heading) {
			return section.Lines
		}
	}
	return nil
}

// ticketBodySections splits a body on level-2 headings (subsections stay
// inside their section), drops blank lines and HTML comments outside fenced
// code, and keeps any text before the first heading as an untitled section.
func ticketBodySections(body string) []ticketSection {
	var sections []ticketSection
	current := ticketSection{}
	fenced := false
	for _, line := range strings.Split(stripHTMLComments(body), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fenced = !fenced
		}
		if !fenced && strings.HasPrefix(line, "## ") {
			if current.Heading != "" || len(current.Lines) > 0 {
				sections = append(sections, current)
			}
			current = ticketSection{Heading: strings.TrimSpace(strings.TrimPrefix(line, "## "))}
			continue
		}
		if !fenced && trimmed == "" {
			continue
		}
		current.Lines = append(current.Lines, strings.TrimRight(line, " \t"))
	}
	if current.Heading != "" || len(current.Lines) > 0 {
		sections = append(sections, current)
	}
	return sections
}

// ticketSectionByHeading returns one level-2 section by heading (exact, then prefix,
// case-insensitive) with its subsections; ok is false when none matches.
func ticketSectionByHeading(body, heading string) (ticketSection, bool) {
	heading = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(heading), "#"))
	sections := ticketBodySections(body)
	for _, section := range sections {
		if strings.EqualFold(firstNonEmpty(section.Heading, "Preamble"), heading) {
			return section, true
		}
	}
	for _, section := range sections {
		if heading != "" && strings.HasPrefix(strings.ToLower(section.Heading), strings.ToLower(heading)) {
			return section, true
		}
	}
	return ticketSection{}, false
}

func shortHash(value string) string {
	value = strings.TrimPrefix(strings.TrimSpace(value), "sha256:")
	if len(value) > 10 {
		return value[:10]
	}
	return value
}
