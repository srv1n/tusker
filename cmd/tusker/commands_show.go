package main

import (
	"fmt"
	"os"
	"strings"
	"time"
)

type showTaskStatusProjection struct {
	Schema              string                             `json:"schema"`
	ReadOnly            bool                               `json:"readOnly"`
	ID                  string                             `json:"id"`
	Kind                string                             `json:"kind"`
	Title               string                             `json:"title"`
	Status              string                             `json:"status"`
	Readiness           string                             `json:"readiness,omitempty"`
	StateRev            string                             `json:"state_rev,omitempty"`
	View                string                             `json:"view"`
	DependencyContracts dependencyContractReviewProjection `json:"dependencyContracts"`
	State               *taskState                         `json:"state,omitempty"`
}

// showNoteCmd prints a slice of a vault note. `tusker show` routes here for
// task, epic, and other vault records; see showRun in show_list_cmd.go.
func showNoteCmd(args Args) error {
	vaultPath, err := resolveVaultPath(args, false)
	if err != nil {
		return err
	}
	id := firstNonEmpty(args.String("id"), args.String("_pos0"))
	if strings.TrimSpace(id) == "" {
		return tuskerError(errorMissingArg, "show requires an id", withHint("use `tusker show <ID>`"))
	}
	notes, err := listAllNotes(vaultPath)
	if err != nil {
		return err
	}
	note, err := resolveNoteFromNotes(notes, id)
	if err != nil {
		return err
	}
	idx := v7IndexFromNotes(notes)
	if args.Bool("json") {
		var state *taskState
		contracts := newDependencyContractReviewProjection()
		if noteDisplayKind(note.Data) == "task" {
			computed := cliTaskStateWithIndex(vaultPath, note, idx)
			state = &computed
			contracts = dependencyContractReviewForTask(idx, note)
		}
		emitJSON(showTaskStatusProjection{
			Schema: "tusker.task-status/v1", ReadOnly: true,
			ID: stringField(note.Data, "id"), Kind: noteDisplayKind(note.Data),
			Title: stringField(note.Data, "title"), Status: stringField(note.Data, "status"),
			Readiness: stringField(v7LiveTaskNote(vaultPath, note, idx).Data, "readiness"), StateRev: stringField(note.Data, "state_rev"), View: renderTicket(note, vaultPath, idx),
			DependencyContracts: contracts, State: state,
		})
		return nil
	}
	switch {
	case args.Bool("full"):
		content, err := readText(note.AbsolutePath)
		if err != nil {
			return err
		}
		fmt.Print(ensureTrailingNewline(content))
	case args.Bool("evidence"):
		printSectionOrFallback(note, "## Evidence")
	case args.Bool("verification"):
		fmt.Print(verificationView(note, args))
	case strings.TrimSpace(args.String("section")) != "":
		printTicketSection(note, args.String("section"))
	default:
		if noteDisplayKind(note.Data) == "epic" {
			now := time.Now().UTC()
			if detail, ok := buildNowUnit(nowInputFromNotes(notes, now), stringField(note.Data, "id")); ok {
				fmt.Print(nowProgressLines(detail, now))
			}
		}
		fmt.Print(renderTicket(note, vaultPath, idx))
	}
	return nil
}

// verificationView is the checks with their last results, the close summary,
// and the tail of the Verification log.
func verificationView(note Note, args Args) string {
	lines := ticketCheckLines(note.Body)
	for _, field := range []struct{ key, label string }{
		{"verification_summary", "Verification"}, {"verified_by", "Verified by"}, {"verified_at", "Verified at"},
		{"close_summary", "Close"}, {"closed_by", "Closed by"},
	} {
		if value := strings.TrimSpace(stringField(note.Data, field.key)); value != "" {
			lines = append(lines, field.label+": "+value)
		}
	}
	if content := strings.TrimSpace(sectionContent(note.Body, "## Verification log")); content != "" {
		limit := atoiSafe(args.String("lines"))
		if limit <= 0 {
			limit = 5
		}
		logLines, total := boundedNonEmptyTail(content, limit)
		lines = append(lines, fmt.Sprintf("Verification log: last %d of %d entries", len(logLines), total))
		lines = append(lines, logLines...)
		if total > len(logLines) {
			lines = append(lines, `Full log: tusker show `+stringField(note.Data, "id")+` --section "Verification log"`)
		}
	}
	if len(lines) == 0 {
		lines = append(lines, "(no Verification table, summary or log)")
	}
	return ticketHeaderLine(note) + "\n" + strings.Join(lines, "\n") + "\n"
}

// printTicketSection prints one level-2 section with its subsections; a
// deeper heading falls back to the exact-heading match.
func printTicketSection(note Note, heading string) {
	if section, ok := ticketSectionByHeading(note.Body, heading); ok && !strings.HasPrefix(strings.TrimSpace(heading), "###") {
		fmt.Printf("%s\n## %s\n%s\n", ticketHeaderLine(note), section.Heading, strings.Join(section.Lines, "\n"))
		return
	}
	heading = strings.TrimSpace(heading)
	if !strings.HasPrefix(heading, "#") {
		heading = "## " + heading
	}
	printSectionOrFallback(note, heading)
}

func boundedNonEmptyTail(content string, limit int) ([]string, int) {
	var nonEmpty []string
	for _, line := range strings.Split(content, "\n") {
		if strings.TrimSpace(line) != "" {
			nonEmpty = append(nonEmpty, line)
		}
	}
	if limit >= len(nonEmpty) {
		return nonEmpty, len(nonEmpty)
	}
	return nonEmpty[len(nonEmpty)-limit:], len(nonEmpty)
}

func printSectionOrFallback(note Note, heading string) {
	content := strings.TrimSpace(sectionContent(note.Body, heading))
	if content == "" {
		fmt.Fprintf(os.Stdout, "%s\n(no %s section)\n", noteHeaderLine(note), strings.TrimPrefix(heading, "## "))
		return
	}
	fmt.Fprintf(os.Stdout, "%s\n\n%s\n", noteHeaderLine(note), content)
}

// v7LiveTaskNote overlays the readiness and next-step fields projected from
// the live index (dependencies, gates, status) onto a task note, so a read
// surface never repeats a wait a since-cleared blocker left in frontmatter.
func v7LiveTaskNote(vaultPath string, note Note, idx v7Index) Note {
	if noteDisplayKind(note.Data) != "task" || len(idx.Tasks) == 0 || !strings.HasSuffix(stringField(note.Data, "schema"), "/v7") {
		return note
	}
	projected := v7ProjectedTaskState(vaultPath, note, idx)
	data := cloneNoteData(note.Data)
	for _, key := range []string{"readiness", "next_owner", "next_source", "next_ref", "next_action"} {
		if value, ok := projected[key]; ok {
			data[key] = value
		}
	}
	note.Data = data
	return note
}

func noteHeaderLine(note Note) string {
	return fmt.Sprintf("%s  %s  %s  %s", stringField(note.Data, "id"), noteDisplayKind(note.Data), stringField(note.Data, "status"), stringField(note.Data, "title"))
}

func noteDisplayKind(data map[string]any) string {
	if strings.HasSuffix(stringField(data, "schema"), "/v7") {
		return firstNonEmpty(stringField(data, "kind"), stringField(data, "type"))
	}
	return firstNonEmpty(stringField(data, "type"), stringField(data, "kind"))
}
