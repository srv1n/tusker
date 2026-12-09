package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// `tusker archive` moves tasks closed lifecycle.archive_days ago, and landed
// waves whose members all qualify, to .tusker/archive/<YYYY-MM>/ under their
// own file names. Nothing is deleted (`tusker purge` is the one command that
// deletes, and only cancelled work; see purge_cmd.go).
//
// Every vault scan (listAllNotes and friends) skips archive/, so lists, now,
// waves, epics, serve and validation never see archived records. They stay
// reachable through v7ArchiveLookup, which the index carries:
//   - `tusker show <ID>` falls back to it and says "archived";
//   - a dependency on an archived task resolves to its recorded (closed) state;
//   - ID allocation counts archived and purged IDs, so an ID is never reused.
//
// A task is held back while an open gate or escalation names it, or while its
// wave is still live: a wave and its members move together.

const archiveDirName = "archive"

// v7ArchiveLookup finds archived records by ID. The ID list comes from file
// names alone (no parsing); a record's front matter is read on first use.
type v7ArchiveLookup struct {
	vault string
	once  sync.Once
	paths map[string]string
	mu    sync.Mutex
	notes map[string]Note
	// purged is every ID `tusker purge` deleted, from archive/purged.tsv.
	purged map[string]bool
}

func newV7ArchiveLookup(vault string) *v7ArchiveLookup {
	if strings.TrimSpace(vault) == "" {
		return nil
	}
	return &v7ArchiveLookup{vault: vault}
}

func archiveRoot(vault string) string {
	return filepath.Join(vault, archiveDirName)
}

func (a *v7ArchiveLookup) load() {
	a.once.Do(func() {
		a.paths = map[string]string{}
		a.notes = map[string]Note{}
		a.purged = map[string]bool{}
		for _, id := range readPurgedIDs(a.vault) {
			a.purged[id] = true
		}
		months, err := os.ReadDir(archiveRoot(a.vault))
		if err != nil {
			return
		}
		for _, month := range months {
			if !month.IsDir() {
				continue
			}
			dir := filepath.Join(archiveRoot(a.vault), month.Name())
			entries, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			for _, entry := range entries {
				name := entry.Name()
				if entry.IsDir() || !strings.HasSuffix(name, ".md") {
					continue
				}
				id := strings.ToUpper(strings.TrimSuffix(name, ".md"))
				a.paths[id] = filepath.Join(dir, name)
			}
		}
	})
}

// IDs are every archived record ID.
func (a *v7ArchiveLookup) IDs() []string {
	if a == nil {
		return nil
	}
	a.load()
	ids := make([]string, 0, len(a.paths))
	for id := range a.paths {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// ReservedIDs is every ID that must never be allocated again: archived
// records and purged ones (their tombstones live in archive/purged.tsv).
func (a *v7ArchiveLookup) ReservedIDs() []string {
	if a == nil {
		return nil
	}
	ids := a.IDs()
	for id := range a.purged {
		if !a.Has(id) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// Reserved reports whether id is archived or purged.
func (a *v7ArchiveLookup) Reserved(id string) bool {
	if a == nil {
		return false
	}
	a.load()
	return a.Has(id) || a.purged[strings.ToUpper(strings.TrimSpace(id))]
}

func (a *v7ArchiveLookup) Has(id string) bool {
	if a == nil {
		return false
	}
	a.load()
	_, ok := a.paths[strings.ToUpper(strings.TrimSpace(id))]
	return ok
}

// Note reads one archived record.
func (a *v7ArchiveLookup) Note(id string) (Note, bool) {
	if a == nil {
		return Note{}, false
	}
	a.load()
	id = strings.ToUpper(strings.TrimSpace(id))
	path, ok := a.paths[id]
	if !ok {
		return Note{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if note, ok := a.notes[id]; ok {
		return note, true
	}
	data, body, err := parseFrontmatterMustRead(path)
	if err != nil {
		return Note{}, false
	}
	rel, err := filepath.Rel(a.vault, path)
	if err != nil {
		rel = path
	}
	note := Note{AbsolutePath: path, RelativePath: filepath.ToSlash(rel), Data: data, Body: body}
	a.notes[id] = note
	return note, true
}

// archivedTask is an archived task by ID.
func (idx v7Index) archivedTask(id string) (Note, bool) {
	note, ok := idx.archive.Note(id)
	if !ok || effectiveV7Kind(note.Data) != "task" {
		return Note{}, false
	}
	return note, true
}

// dependencyTask resolves a task ID for dependency checks: the live task, or
// the archived one, which is closed.
func (idx v7Index) dependencyTask(id string) (Note, bool) {
	if note, ok := idx.Tasks[id]; ok {
		return note, true
	}
	return idx.archivedTask(id)
}

// withV7Archive attaches the vault's archive to an index built by hand.
func withV7Archive(idx v7Index, vault string) v7Index {
	if idx.archive == nil {
		idx.archive = newV7ArchiveLookup(vault)
	}
	return idx
}

// vaultRootOfNotes recovers the vault a scan came from: AbsolutePath is
// vault + "/" + RelativePath.
func vaultRootOfNotes(notes []Note) string {
	for _, note := range notes {
		abs, rel := filepath.ToSlash(note.AbsolutePath), strings.TrimPrefix(note.RelativePath, "/")
		if rel != "" && strings.HasSuffix(abs, "/"+rel) {
			return filepath.FromSlash(strings.TrimSuffix(abs, "/"+rel))
		}
	}
	return ""
}

// listArchivedNotes is every archived record, front matter only.
func listArchivedNotes(vault string) ([]Note, error) {
	return listAllNotesWithOptions(vault, noteLoadOptions{ArchiveOnly: true, FrontmatterOnly: true})
}

type archiveMove struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Status   string `json:"status"`
	ClosedAt string `json:"closed_at"`
	From     string `json:"from"`
	To       string `json:"to"`
}

type archiveHold struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

type archivePlan struct {
	Moves []archiveMove `json:"moves"`
	Held  []archiveHold `json:"held"`
	Days  int           `json:"days"`
}

func (p archivePlan) counts() (tasks, waves int) {
	for _, move := range p.Moves {
		if move.Kind == "wave" {
			waves++
		} else {
			tasks++
		}
	}
	return tasks, waves
}

// planArchive lists what `tusker archive` would move now.
func planArchive(vault string, idx v7Index, now time.Time, cfg lifecycleConfig) archivePlan {
	plan := archivePlan{Moves: []archiveMove{}, Held: []archiveHold{}, Days: cfg.ArchiveDays}
	cutoff := cfg.archiveAfter()
	referenced := map[string]string{}
	for _, gate := range sortedV7Gates(idx) {
		if strings.EqualFold(stringField(gate.Data, "status"), "open") {
			for id := range idx.Tasks {
				if v7GateTouchesTask(gate, id) {
					referenced[id] = "open gate " + stringField(gate.Data, "id")
				}
			}
		}
	}
	for _, esc := range idx.Escalations {
		if !strings.EqualFold(stringField(esc.Data, "status"), "acknowledged") {
			if id := stringField(esc.Data, "task"); id != "" {
				referenced[id] = "open escalation " + stringField(esc.Data, "id")
			}
		}
	}
	taskOld := func(task Note) (time.Time, bool) {
		if !lifecycleTerminalStatus(stringField(task.Data, "status")) {
			return time.Time{}, false
		}
		closed, ok := taskClosedAt(task.Data)
		return closed, ok && now.Sub(closed) >= cutoff
	}
	move := func(note Note, kind string, closed time.Time) archiveMove {
		to := filepath.Join(archiveRoot(vault), closed.UTC().Format("2006-01"), filepath.Base(note.AbsolutePath))
		return archiveMove{
			ID: stringField(note.Data, "id"), Kind: kind, Status: stringField(note.Data, "status"),
			ClosedAt: closed.UTC().Format(time.RFC3339), From: note.AbsolutePath, To: to,
		}
	}
	tasks := sortedV7Tasks(idx)
	waveOf := map[string]string{}
	for _, wave := range sortedV7Waves(idx) {
		waveID := stringField(wave.Data, "id")
		members := waveMemberIDs(wave, tasks)
		for _, id := range members {
			waveOf[id] = waveID
		}
		var latest time.Time
		allClosed := true
		var blocker string
		for _, id := range members {
			task, ok := idx.Tasks[id]
			if !ok {
				continue
			}
			closed, old := taskOld(task)
			if !lifecycleTerminalStatus(stringField(task.Data, "status")) {
				allClosed = false
			}
			if !old && blocker == "" {
				if lifecycleTerminalStatus(stringField(task.Data, "status")) {
					blocker = id + " closed under " + fmt.Sprint(cfg.ArchiveDays) + " days ago"
				} else {
					blocker = id + " is still " + stringField(task.Data, "status")
				}
			}
			if reason, ok := referenced[id]; ok && blocker == "" {
				blocker = id + " is named by an " + reason
			}
			if closed.After(latest) {
				latest = closed
			}
		}
		if landed, ok := nowParseTime(stringField(wave.Data, "landed_at")); ok && landed.After(latest) {
			latest = landed
		}
		if latest.IsZero() {
			latest, _ = taskLastTouched(wave.Data)
		}
		finished := strings.EqualFold(stringField(wave.Data, "status"), "landed") || (allClosed && len(members) > 0)
		switch {
		case !finished:
			continue
		case blocker != "":
			plan.Held = append(plan.Held, archiveHold{ID: waveID, Reason: blocker})
			continue
		case latest.IsZero() || now.Sub(latest) < cutoff:
			continue
		}
		plan.Moves = append(plan.Moves, move(wave, "wave", latest))
		for _, id := range members {
			if task, ok := idx.Tasks[id]; ok {
				closed, _ := taskOld(task)
				plan.Moves = append(plan.Moves, move(task, "task", closed))
			}
		}
	}
	moving := map[string]bool{}
	for _, m := range plan.Moves {
		moving[m.ID] = true
	}
	for _, task := range tasks {
		id := stringField(task.Data, "id")
		if moving[id] {
			continue
		}
		closed, old := taskOld(task)
		if !old {
			continue
		}
		if waveID, ok := waveOf[id]; ok {
			if _, live := idx.Waves[waveID]; live {
				plan.Held = append(plan.Held, archiveHold{ID: id, Reason: "its wave " + waveID + " is not archived yet"})
				continue
			}
		}
		if reason, ok := referenced[id]; ok {
			plan.Held = append(plan.Held, archiveHold{ID: id, Reason: "named by an " + reason})
			continue
		}
		plan.Moves = append(plan.Moves, move(task, "task", closed))
	}
	sort.SliceStable(plan.Moves, func(i, j int) bool { return plan.Moves[i].ID < plan.Moves[j].ID })
	sort.SliceStable(plan.Held, func(i, j int) bool { return plan.Held[i].ID < plan.Held[j].ID })
	return plan
}

// applyArchive moves every planned file. It refuses to overwrite and stops at
// the first failure; moves already made stay made and are returned.
func applyArchive(plan archivePlan) ([]archiveMove, error) {
	done := []archiveMove{}
	for _, move := range plan.Moves {
		if fileExists(move.To) {
			return done, tuskerError(errorIDCollision, "archive target already exists: "+move.To, withPath(move.To), withHint("an archived record already has this file name; inspect both files before archiving again"))
		}
		if err := ensureDir(filepath.Dir(move.To)); err != nil {
			return done, err
		}
		if err := os.Rename(move.From, move.To); err != nil {
			return done, err
		}
		invalidateCachedNote(move.From)
		done = append(done, move)
	}
	return done, nil
}

func archiveCmd(args Args) error {
	vault, err := resolveVaultPath(args, false)
	if err != nil {
		return err
	}
	cfg := loadLifecycleConfig(vault)
	if days := atoiSafe(args.String("days")); days > 0 {
		cfg.ArchiveDays = days
	}
	idx, err := loadV7Index(vault)
	if err != nil {
		return err
	}
	plan := planArchive(vault, idx, time.Now().UTC(), cfg)
	dryRun := args.Bool("dry-run")
	if !dryRun {
		if err := ensureV7ControlMutation(vault, args); err != nil {
			return err
		}
	}
	moved := []archiveMove{}
	var bumped []string
	var applyErr error
	if !dryRun {
		moved, applyErr = applyArchive(plan)
		if applyErr == nil {
			bumped, applyErr = applyStaleEscalationBumps(vault, time.Now().UTC())
		}
	}
	repo := v7RepoRoot(vault)
	var changed []string
	for _, move := range moved {
		changed = append(changed, repoRelative(repo, move.From), repoRelative(repo, move.To))
	}
	for _, path := range bumped {
		changed = append(changed, repoRelative(repo, path))
	}
	var commit string
	if applyErr == nil && args.Bool("commit") && len(changed) > 0 {
		tasks, waves := archivePlan{Moves: moved}.counts()
		commit, applyErr = commitExplicitPaths(repo, changed, fmt.Sprintf("Archive %d closed tasks and %d waves (tusker archive)", tasks, waves))
	}
	if args.Bool("json") {
		emitJSON(map[string]any{"ok": applyErr == nil, "dry_run": dryRun, "days": cfg.ArchiveDays, "moves": plan.Moves, "moved": len(moved), "held": plan.Held, "changed_files": changed, "stale_escalations_raised": len(bumped), "commit": commit})
		return afterResultEmitted(applyErr)
	}
	tasks, waves := plan.counts()
	verb := "Archived"
	if dryRun {
		verb = "Would archive"
	}
	fmt.Printf("%s %d tasks and %d waves closed %d+ days ago into %s/<YYYY-MM>/\n", verb, tasks, waves, cfg.ArchiveDays, repoRelative(repo, archiveRoot(vault)))
	if args.Bool("verbose") || dryRun {
		for _, move := range plan.Moves {
			fmt.Printf("  %s %-12s %-10s closed %s -> %s\n", move.Kind, move.ID, move.Status, move.ClosedAt[:10], repoRelative(repo, move.To))
		}
	}
	if len(plan.Held) > 0 {
		fmt.Printf("%d held back (open wave, gate or escalation):", len(plan.Held))
		for i, hold := range plan.Held {
			if i == 5 && !args.Bool("verbose") {
				fmt.Printf(" +%d more (--verbose)", len(plan.Held)-5)
				break
			}
			fmt.Printf(" %s (%s);", hold.ID, hold.Reason)
		}
		fmt.Println()
	}
	if len(bumped) > 0 {
		fmt.Printf("Raised %d stale unacknowledged escalations one severity level.\n", len(bumped))
	}
	if applyErr != nil {
		return applyErr
	}
	if !dryRun && len(changed) > 0 {
		if commit != "" {
			fmt.Printf("Committed %s (%d paths).\n", commit, len(changed))
		} else {
			fmt.Printf("Changed %d paths; commit them with explicit paths (`git status --short %s`), or rerun with --commit.\n", len(changed), repoRelative(repo, vault))
		}
	}
	return nil
}

func repoRelative(repo, path string) string {
	if rel, err := filepath.Rel(repo, path); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return path
}

// commitExplicitPaths stages exactly paths (a path that no longer exists is
// staged as removed) and commits only them, leaving anything else staged
// untouched. It returns the short commit hash.
func commitExplicitPaths(repo string, paths []string, message string) (string, error) {
	paths = uniqueStrings(paths)
	if len(paths) == 0 {
		return "", nil
	}
	var present, gone []string
	for _, path := range paths {
		if fileExists(filepath.Join(repo, filepath.FromSlash(path))) {
			present = append(present, path)
		} else {
			gone = append(gone, path)
		}
	}
	git := func(args ...string) (string, error) {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("git %s: %v: %s", args[0], err, strings.TrimSpace(string(out)))
		}
		return strings.TrimSpace(string(out)), nil
	}
	// A removed path goes into the commit only when the index tracked it; a
	// record created and archived between two commits has nothing to remove.
	var removed []string
	for _, chunk := range chunkStrings(gone, 200) {
		out, err := git(append([]string{"ls-files", "--"}, chunk...)...)
		if err != nil {
			return "", err
		}
		for _, line := range strings.Split(out, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				removed = append(removed, line)
			}
		}
	}
	for _, chunk := range chunkStrings(removed, 200) {
		if _, err := git(append([]string{"rm", "--cached", "--quiet", "--"}, chunk...)...); err != nil {
			return "", err
		}
	}
	// A gitignored path that git does not track (a repo that ignores .tusker/)
	// is not ours to force in: leave it out rather than fail the add.
	ignored := map[string]bool{}
	for _, chunk := range chunkStrings(present, 200) {
		out, _ := git(append([]string{"check-ignore", "--no-index", "--"}, chunk...)...)
		for _, line := range strings.Split(out, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				ignored[line] = true
			}
		}
	}
	if len(ignored) > 0 {
		tracked := map[string]bool{}
		var candidates []string
		for path := range ignored {
			candidates = append(candidates, path)
		}
		for _, chunk := range chunkStrings(candidates, 200) {
			out, _ := git(append([]string{"ls-files", "--"}, chunk...)...)
			for _, line := range strings.Split(out, "\n") {
				if line = strings.TrimSpace(line); line != "" {
					tracked[line] = true
				}
			}
		}
		kept := present[:0]
		for _, path := range present {
			if !ignored[path] || tracked[path] {
				kept = append(kept, path)
			}
		}
		present = kept
	}
	for _, chunk := range chunkStrings(present, 200) {
		if _, err := git(append([]string{"add", "--"}, chunk...)...); err != nil {
			return "", err
		}
	}
	commitPaths := append(append([]string{}, present...), removed...)
	if len(commitPaths) == 0 {
		return "", nil
	}
	// Commit through a pathspec file so a long list never hits ARG_MAX, and
	// only these paths go in even if other files are staged.
	list, err := os.CreateTemp("", "tusker-commit-paths-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(list.Name())
	if _, err := list.WriteString(strings.Join(commitPaths, "\n") + "\n"); err != nil {
		return "", err
	}
	_ = list.Close()
	if _, err := git("commit", "--quiet", "-m", message, "--pathspec-from-file="+list.Name()); err != nil {
		return "", err
	}
	return git("rev-parse", "--short", "HEAD")
}

func chunkStrings(items []string, size int) [][]string {
	var out [][]string
	for len(items) > size {
		out = append(out, items[:size])
		items = items[size:]
	}
	if len(items) > 0 {
		out = append(out, items)
	}
	return out
}

// archivedShowTarget returns the archived record for id when no live record
// has that ID.
func archivedShowTarget(args Args, id string) (string, Note, bool) {
	vault, err := resolveVaultPath(args, false)
	if err != nil {
		return "", Note{}, false
	}
	lookup := newV7ArchiveLookup(vault)
	if !lookup.Has(id) {
		return "", Note{}, false
	}
	if _, err := resolveNote(vault, id); err == nil {
		return "", Note{}, false
	}
	note, ok := lookup.Note(id)
	return vault, note, ok
}

// showArchived prints an archived task or wave. It is read-only: archived
// records are history and nothing edits them in place.
func showArchived(args Args, vault string, note Note) error {
	id := stringField(note.Data, "id")
	closed, ok := taskClosedAt(note.Data)
	when := formatTouched(closed, ok)
	idx, err := loadV7Index(vault)
	if err != nil {
		return err
	}
	repo := v7RepoRoot(vault)
	path := repoRelative(repo, note.AbsolutePath)
	view := ""
	if effectiveV7Kind(note.Data) == "task" {
		view = renderTicket(note, vault, idx)
	} else {
		raw, err := readText(note.AbsolutePath)
		if err != nil {
			return err
		}
		view = raw
	}
	if args.Bool("json") {
		emitJSON(map[string]any{
			"ok": true, "archived": true, "id": id, "kind": effectiveV7Kind(note.Data),
			"title": stringField(note.Data, "title"), "status": stringField(note.Data, "status"),
			"closed_at": when, "path": path, "view": view,
		})
		return nil
	}
	fmt.Printf("ARCHIVED %s · %s %s · %s (read-only history; `tusker list --archived` lists the archive)\n", id, stringField(note.Data, "status"), shortDate(when), path)
	if args.Bool("full") && effectiveV7Kind(note.Data) == "task" {
		raw, err := readText(note.AbsolutePath)
		if err != nil {
			return err
		}
		view = raw
	}
	fmt.Print(ensureTrailingNewline(view))
	return nil
}
