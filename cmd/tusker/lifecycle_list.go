package main

import (
	"fmt"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"
)

// `tusker list --archived` and `tusker list --stale` (the triage table).

func listArchivedCmd(args Args) error {
	vault, err := resolveVaultPath(args, false)
	if err != nil {
		return err
	}
	notes, err := listArchivedNotes(vault)
	if err != nil {
		return err
	}
	epic := strings.ToUpper(strings.TrimSpace(firstNonEmpty(args.String("epic"), args.String("_pos0"))))
	status := strings.ToLower(strings.TrimSpace(args.String("status")))
	waveID := strings.ToUpper(strings.TrimSpace(args.String("wave")))
	items := []map[string]any{}
	for _, note := range notes {
		id := stringField(note.Data, "id")
		kind := effectiveV7Kind(note.Data)
		if epic != "" && !strings.EqualFold(firstNonEmpty(wikiTarget(note.Data["epic"]), v7EpicFromTaskID(id)), epic) {
			continue
		}
		if status != "" && !strings.EqualFold(stringField(note.Data, "status"), status) {
			continue
		}
		if waveID != "" && !strings.EqualFold(stringField(note.Data, "wave"), waveID) && !strings.EqualFold(id, waveID) {
			continue
		}
		closed, _ := taskClosedAt(note.Data)
		items = append(items, map[string]any{
			"id": id, "kind": kind, "status": stringField(note.Data, "status"), "title": stringField(note.Data, "title"),
			"epic": wikiTarget(note.Data["epic"]), "wave": stringField(note.Data, "wave"),
			"closed_at": formatTouched(closed, !closed.IsZero()), "path": note.RelativePath, "archived": true,
		})
	}
	sort.Slice(items, func(i, j int) bool { return toString(items[i]["id"]) < toString(items[j]["id"]) })
	if args.Bool("json") {
		emitJSON(map[string]any{"ok": true, "count": len(items), "items": items})
		return nil
	}
	if len(items) == 0 {
		fmt.Println("(nothing archived)")
		return nil
	}
	for _, item := range items {
		fmt.Printf("%-11s %-10s %-10s %s\n", item["id"], item["status"], shortDate(toString(item["closed_at"])), nowShort(toString(item["title"]), 70))
	}
	fmt.Printf("%d archived (tusker show <ID> reads one)\n", len(items))
	return nil
}

func shortDate(value string) string {
	if len(value) >= 10 {
		return value[:10]
	}
	return value
}

type staleRow struct {
	ID             string `json:"id"`
	Status         string `json:"status"`
	Epic           string `json:"epic"`
	Wave           string `json:"wave,omitempty"`
	Title          string `json:"title"`
	UpdatedAt      string `json:"updated_at"`
	IdleDays       int    `json:"idle_days"`
	Dependents     int    `json:"dependents"`
	CommitsSubject int    `json:"commits_subject"`
	CommitsBody    int    `json:"commits_body"`
	ParkReason     string `json:"park_reason,omitempty"`
}

// staleTriageRows lists open tasks untouched for days, with the evidence a
// triage decision needs: open dependents, and how many commits name the ID in
// their subject (strong: the work probably landed) or only in their body.
func staleTriageRows(vault string, idx v7Index, now time.Time, days int) []staleRow {
	cutoff := time.Duration(days) * 24 * time.Hour
	dependents := map[string]int{}
	for _, task := range idx.Tasks {
		if lifecycleTerminalStatus(stringField(task.Data, "status")) {
			continue
		}
		for _, edge := range v7TaskDependencyEdges(task, idx) {
			dependents[edge.ID]++
		}
	}
	subject, body := commitMentions(v7RepoRoot(vault))
	rows := []staleRow{}
	for _, task := range sortedV7Tasks(idx) {
		status := stringField(task.Data, "status")
		if lifecycleTerminalStatus(status) || strings.TrimSpace(stringField(task.Data, "owner")) != "" || strings.EqualFold(status, "in_progress") {
			continue
		}
		touched, ok := taskLastTouched(task.Data)
		if !ok || now.Sub(touched) < cutoff {
			continue
		}
		id := stringField(task.Data, "id")
		rows = append(rows, staleRow{
			ID: id, Status: status, Epic: firstNonEmpty(wikiTarget(task.Data["epic"]), v7EpicFromTaskID(id)),
			Wave: stringField(task.Data, "wave"), Title: stringField(task.Data, "title"),
			UpdatedAt: formatTouched(touched, ok), IdleDays: int(now.Sub(touched).Hours() / 24),
			Dependents: dependents[id], CommitsSubject: subject[id], CommitsBody: body[id],
			ParkReason: stringField(task.Data, "park_reason"),
		})
	}
	return rows
}

var commitTaskIDPattern = regexp.MustCompile(`\b[A-Z][A-Z0-9]{1,9}-T-\d{4}\b`)

// commitMentions counts, per task ID, the commits on HEAD naming it in the
// subject, and the commits naming it only in the body. One git log pass.
func commitMentions(repo string) (subject, body map[string]int) {
	subject, body = map[string]int{}, map[string]int{}
	out, err := exec.Command("git", "-C", repo, "log", "--format=%x1e%s%x1f%b").Output()
	if err != nil {
		return subject, body
	}
	for _, commit := range strings.Split(string(out), "\x1e") {
		subj, rest, _ := strings.Cut(commit, "\x1f")
		inSubject := map[string]bool{}
		for _, id := range commitTaskIDPattern.FindAllString(subj, -1) {
			if !inSubject[id] {
				inSubject[id] = true
				subject[id]++
			}
		}
		inBody := map[string]bool{}
		for _, id := range commitTaskIDPattern.FindAllString(rest, -1) {
			if !inSubject[id] && !inBody[id] {
				inBody[id] = true
				body[id]++
			}
		}
	}
	return subject, body
}

func listStaleCmd(args Args) error {
	vault, err := resolveVaultPath(args, false)
	if err != nil {
		return err
	}
	cfg := loadLifecycleConfig(vault)
	days := cfg.StillWantedDays
	if value := atoiSafe(args.String("days")); value > 0 {
		days = value
	}
	idx, err := loadV7Index(vault)
	if err != nil {
		return err
	}
	rows := staleTriageRows(vault, idx, time.Now().UTC(), days)
	if epic := strings.ToUpper(strings.TrimSpace(firstNonEmpty(args.String("epic"), args.String("_pos0")))); epic != "" {
		kept := rows[:0]
		for _, row := range rows {
			if strings.EqualFold(row.Epic, epic) {
				kept = append(kept, row)
			}
		}
		rows = kept
	}
	if args.Bool("json") {
		emitJSON(map[string]any{"ok": true, "days": days, "count": len(rows), "items": rows})
		return nil
	}
	if len(rows) == 0 {
		fmt.Printf("(no open task untouched %d+ days)\n", days)
		return nil
	}
	fmt.Printf("%-11s %-8s %-8s %4s %4s %4s %4s  %s\n", "ID", "STATUS", "WAVE", "IDLE", "DEPS", "SUBJ", "BODY", "TITLE")
	for _, row := range rows {
		fmt.Printf("%-11s %-8s %-8s %3dd %4d %4d %4d  %s\n", row.ID, row.Status, fallback(row.Wave, "-"), row.IdleDays, row.Dependents, row.CommitsSubject, row.CommitsBody, nowShort(row.Title, 60))
	}
	fmt.Printf("%d open tasks untouched %d+ days. DEPS = open tasks depending on it; SUBJ/BODY = commits naming the ID in the subject (strong evidence it landed) or only the body.\n", len(rows), days)
	return nil
}
