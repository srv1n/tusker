package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// `tusker purge` deletes cancelled tasks, and everything that only existed for
// them, so cancelled work stops weighing on the repo. It is the one command
// that deletes tracker records; it refuses every status but cancelled.
//
// A task file cannot just be removed: waves list their members, escalations and
// gates point at tasks, and other tasks depend on them. Purge cascades:
//   - wave member lists lose the purged IDs; a wave left with no members, or
//     with only cancelled ones, is deleted;
//   - gates and escalations that point only at purged tasks are deleted; a gate
//     that also touches a live task is left alone while open, and only loses
//     the purged links once it is closed;
//   - other tasks (live and archived) lose their dependency, dependency
//     contract, gate, wave and superseded_by links to purged records;
//   - the tasks' evidence, attempt and closeout files go with them;
//   - epic managed blocks are refreshed the way stop does.
// Prose in a live task's body is never rewritten.
//
// Every deleted ID gets one line in archive/purged.tsv, which ID allocation
// reads (v7ArchiveLookup.ReservedIDs), so a purged ID is never issued again.
// Columns: id, title, cancelled_at, purged_at, by, reason.
//
// A real run ends by validating the vault in process; a purge that introduces
// validation errors is reported and never committed.

const purgeTombstoneName = "purged.tsv"

func purgeTombstonePath(vault string) string {
	return filepath.Join(archiveRoot(vault), purgeTombstoneName)
}

// readPurgedIDs is the first column of archive/purged.tsv.
func readPurgedIDs(vault string) []string {
	raw, err := os.ReadFile(purgeTombstonePath(vault))
	if err != nil {
		return nil
	}
	var ids []string
	for _, line := range strings.Split(string(raw), "\n") {
		id := strings.ToUpper(strings.TrimSpace(strings.SplitN(line, "\t", 2)[0]))
		if id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

type purgeRecord struct {
	ID          string `json:"id"`
	Title       string `json:"title,omitempty"`
	Status      string `json:"status,omitempty"`
	CancelledAt string `json:"cancelled_at,omitempty"`
	Path        string `json:"path"`
	Why         string `json:"why,omitempty"`
}

type purgeEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// purgeSets are the record IDs a purge removes.
type purgeSets struct {
	tasks, gates, waves map[string]bool
}

// purgeLinkEdit is one surviving record that loses links to purged ones.
type purgeLinkEdit struct {
	ID           string   `json:"id"`
	Path         string   `json:"path"`
	Archived     bool     `json:"archived,omitempty"`
	Open         bool     `json:"-"`
	Deps         []string `json:"dependencies,omitempty"`
	Contracts    int      `json:"dependency_contracts,omitempty"`
	Gates        []string `json:"gates,omitempty"`
	Wave         string   `json:"wave,omitempty"`
	SupersededBy string   `json:"superseded_by,omitempty"`
}

func (e purgeLinkEdit) any() bool {
	return len(e.Deps) > 0 || e.Contracts > 0 || len(e.Gates) > 0 || e.Wave != "" || e.SupersededBy != ""
}

type purgePlan struct {
	OlderThan     int             `json:"older_than_days"`
	Tasks         []purgeRecord   `json:"tasks"`
	Waves         []purgeRecord   `json:"waves_deleted"`
	WavesTrimmed  []purgeRecord   `json:"waves_trimmed"`
	Gates         []purgeRecord   `json:"gates_deleted"`
	GatesScrubbed []purgeRecord   `json:"gates_scrubbed"`
	Escalations   []purgeRecord   `json:"escalations_deleted"`
	Edges         []purgeEdge     `json:"dependency_edges_removed"`
	LinkEdits     []purgeLinkEdit `json:"link_edits"`
	Extra         []string        `json:"-"` // evidence and attempt directories, closeout files
	sets          purgeSets
	tombstones    []purgeTombstone
}

type purgeTombstone struct{ id, title, cancelledAt, reason string }

// purgeGateTasks is every task ID a gate blocks or covers.
func purgeGateTasks(gate Note) []string {
	var ids []string
	for _, id := range normalizeList(gate.Data["blocks"]) {
		ids = append(ids, strings.ToUpper(id))
	}
	for _, cover := range normalizeList(gate.Data["covers"]) {
		if head, _, ok := strings.Cut(cover, ":"); ok {
			if head = strings.ToUpper(strings.TrimSpace(head)); v7TaskIDPattern.MatchString(head) {
				ids = append(ids, head)
			}
		}
	}
	return uniqueStrings(ids)
}

// scrubTaskLinks removes links to purged records from a task's front matter
// and reports what it removed.
func scrubTaskLinks(data map[string]any, sets purgeSets) purgeLinkEdit {
	var edit purgeLinkEdit
	if deps := normalizeList(data["dependencies"]); len(deps) > 0 {
		var keep []string
		for _, raw := range deps {
			if id := parseV7DependencyEdge(raw).ID; sets.tasks[id] {
				edit.Deps = append(edit.Deps, id)
			} else {
				keep = append(keep, raw)
			}
		}
		if len(edit.Deps) > 0 {
			if len(keep) == 0 {
				delete(data, "dependencies")
			} else {
				data["dependencies"] = keep
			}
		}
	}
	if rows, ok := data["dependency_contracts"].([]any); ok {
		var keep []any
		for _, row := range rows {
			if m, ok := row.(map[string]any); ok && sets.tasks[strings.ToUpper(stringField(m, "task_id"))] {
				edit.Contracts++
				continue
			}
			keep = append(keep, row)
		}
		if edit.Contracts > 0 {
			if len(keep) == 0 {
				delete(data, "dependency_contracts")
			} else {
				data["dependency_contracts"] = keep
			}
		}
	}
	if gates := normalizeList(data["gates"]); len(gates) > 0 {
		var keep []string
		for _, id := range gates {
			if sets.gates[id] {
				edit.Gates = append(edit.Gates, id)
			} else {
				keep = append(keep, id)
			}
		}
		if len(edit.Gates) > 0 {
			if len(keep) == 0 {
				delete(data, "gates")
			} else {
				data["gates"] = keep
			}
		}
	}
	if wave := stringField(data, "wave"); wave != "" && sets.waves[wave] {
		edit.Wave = wave
		delete(data, "wave")
	}
	if by := stringField(data, "superseded_by"); by != "" && sets.tasks[strings.ToUpper(by)] {
		edit.SupersededBy = by
		delete(data, "superseded_by")
	}
	return edit
}

// scrubWaveMembers drops purged IDs from a wave's member list.
func scrubWaveMembers(data map[string]any, tasks map[string]bool) bool {
	members := normalizeList(data["members"])
	var keep []string
	for _, id := range members {
		if !tasks[id] {
			keep = append(keep, id)
		}
	}
	if len(keep) == len(members) {
		return false
	}
	data["members"] = keep
	return true
}

// scrubGateLinks drops purged task IDs from a gate's blocks and covers.
func scrubGateLinks(data map[string]any, tasks map[string]bool) bool {
	changed := false
	blocks := normalizeList(data["blocks"])
	var keepBlocks []string
	for _, id := range blocks {
		if tasks[strings.ToUpper(id)] {
			changed = true
		} else {
			keepBlocks = append(keepBlocks, id)
		}
	}
	covers := normalizeList(data["covers"])
	var keepCovers []string
	for _, cover := range covers {
		if head, _, ok := strings.Cut(cover, ":"); ok && tasks[strings.ToUpper(strings.TrimSpace(head))] {
			changed = true
		} else {
			keepCovers = append(keepCovers, cover)
		}
	}
	if changed {
		data["blocks"], data["covers"] = keepBlocks, keepCovers
		if len(keepBlocks) == 0 {
			delete(data, "blocks")
		}
		if len(keepCovers) == 0 {
			delete(data, "covers")
		}
	}
	return changed
}

func purgeOneLine(value string) string {
	return strings.Join(strings.Fields(strings.NewReplacer("\t", " ", "\r", " ", "\n", " ").Replace(value)), " ")
}

// planPurge decides what a purge removes and rewrites. It only reads.
func planPurge(vault string, idx v7Index, archived []Note, olderThan int, now time.Time, reason string) purgePlan {
	plan := purgePlan{OlderThan: olderThan}
	sets := purgeSets{tasks: map[string]bool{}, gates: map[string]bool{}, waves: map[string]bool{}}
	type taskRef struct {
		note     Note
		archived bool
	}
	var all []taskRef
	for _, task := range sortedV7Tasks(idx) {
		all = append(all, taskRef{task, false})
	}
	var archivedWaves []Note
	for _, note := range archived {
		switch effectiveV7Kind(note.Data) {
		case "task":
			all = append(all, taskRef{note, true})
		case "wave":
			archivedWaves = append(archivedWaves, note)
		}
	}
	statusOf := map[string]string{}
	for _, ref := range all {
		id := stringField(ref.note.Data, "id")
		status := strings.ToLower(strings.TrimSpace(stringField(ref.note.Data, "status")))
		statusOf[id] = status
		if status != "cancelled" {
			continue
		}
		when, ok := taskClosedAt(ref.note.Data)
		if olderThan > 0 && (!ok || now.Sub(when) < time.Duration(olderThan)*24*time.Hour) {
			continue
		}
		cancelledAt := ""
		if ok {
			cancelledAt = when.UTC().Format(time.RFC3339)
		}
		sets.tasks[id] = true
		plan.Tasks = append(plan.Tasks, purgeRecord{ID: id, Title: stringField(ref.note.Data, "title"), Status: status, CancelledAt: cancelledAt, Path: ref.note.AbsolutePath})
		why := fallback(reason, fallback(strings.TrimSpace(stringField(ref.note.Data, "discard_reason")), "cancelled"))
		plan.tombstones = append(plan.tombstones, purgeTombstone{id, stringField(ref.note.Data, "title"), cancelledAt, why})
		plan.Extra = append(plan.Extra, purgeTaskOwnedPaths(vault, idx, id)...)
	}
	sort.Slice(plan.Tasks, func(i, j int) bool { return plan.Tasks[i].ID < plan.Tasks[j].ID })
	sort.Strings(plan.Extra)
	cascade := "cascade of tusker purge"

	for _, id := range sortedStringKeys(idx.Escalations) {
		esc := idx.Escalations[id]
		if task := strings.ToUpper(stringField(esc.Data, "task")); sets.tasks[task] {
			plan.Escalations = append(plan.Escalations, purgeRecord{ID: id, Title: stringField(esc.Data, "description"), Status: stringField(esc.Data, "status"), Path: esc.AbsolutePath, Why: "points at purged " + task})
			plan.tombstones = append(plan.tombstones, purgeTombstone{id, stringField(esc.Data, "reason"), "", cascade + ": task " + task})
		}
	}

	for _, gate := range sortedV7Gates(idx) {
		id := stringField(gate.Data, "id")
		var purgedRefs, liveRefs []string
		for _, task := range purgeGateTasks(gate) {
			if sets.tasks[task] {
				purgedRefs = append(purgedRefs, task)
			} else {
				liveRefs = append(liveRefs, task)
			}
		}
		switch {
		case len(purgedRefs) == 0:
		case len(liveRefs) == 0:
			sets.gates[id] = true
			plan.Gates = append(plan.Gates, purgeRecord{ID: id, Title: stringField(gate.Data, "title"), Status: stringField(gate.Data, "status"), Path: gate.AbsolutePath, Why: "points only at purged " + strings.Join(purgedRefs, ", ")})
			plan.tombstones = append(plan.tombstones, purgeTombstone{id, stringField(gate.Data, "title"), "", cascade + ": tasks " + strings.Join(purgedRefs, ",")})
		case !strings.EqualFold(stringField(gate.Data, "status"), "open"):
			plan.GatesScrubbed = append(plan.GatesScrubbed, purgeRecord{ID: id, Title: stringField(gate.Data, "title"), Status: stringField(gate.Data, "status"), Path: gate.AbsolutePath, Why: "drops purged " + strings.Join(purgedRefs, ", ")})
		}
	}

	waves := sortedV7Waves(idx)
	waves = append(waves, archivedWaves...)
	sort.SliceStable(waves, func(i, j int) bool { return stringField(waves[i].Data, "id") < stringField(waves[j].Data, "id") })
	for _, wave := range waves {
		id := stringField(wave.Data, "id")
		members := normalizeList(wave.Data["members"])
		var remaining []string
		for _, member := range members {
			if !sets.tasks[member] {
				remaining = append(remaining, member)
			}
		}
		if len(remaining) == len(members) {
			continue
		}
		allDead := true
		for _, member := range remaining {
			if status, known := statusOf[member]; known && status != "cancelled" {
				allDead = false
			}
		}
		rec := purgeRecord{ID: id, Title: stringField(wave.Data, "title"), Status: stringField(wave.Data, "status"), Path: wave.AbsolutePath}
		if allDead {
			sets.waves[id] = true
			rec.Why = "all members purged or cancelled"
			if len(remaining) == 0 {
				rec.Why = "all members purged"
			}
			plan.Waves = append(plan.Waves, rec)
			plan.tombstones = append(plan.tombstones, purgeTombstone{id, rec.Title, "", cascade + ": " + rec.Why})
		} else {
			rec.Why = fmt.Sprintf("%d of %d members purged", len(members)-len(remaining), len(members))
			plan.WavesTrimmed = append(plan.WavesTrimmed, rec)
		}
	}

	for _, ref := range all {
		id := stringField(ref.note.Data, "id")
		if sets.tasks[id] {
			continue
		}
		edit := scrubTaskLinks(cloneNoteData(ref.note.Data), sets)
		if !edit.any() {
			continue
		}
		edit.ID, edit.Path, edit.Archived = id, ref.note.AbsolutePath, ref.archived
		edit.Open = !ref.archived && !lifecycleTerminalStatus(statusOf[id])
		plan.LinkEdits = append(plan.LinkEdits, edit)
		for _, dep := range edit.Deps {
			plan.Edges = append(plan.Edges, purgeEdge{From: id, To: dep})
		}
	}
	sort.Slice(plan.LinkEdits, func(i, j int) bool { return plan.LinkEdits[i].ID < plan.LinkEdits[j].ID })
	plan.sets = sets
	return plan
}

func sortedStringKeys(m map[string]Note) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// purgeTaskOwnedPaths are the evidence and attempt directories and the
// closeout files that belong to one task.
func purgeTaskOwnedPaths(vault string, idx v7Index, id string) []string {
	var paths []string
	for _, dir := range []string{filepath.Join(vault, "evidence", id), filepath.Join(vault, "attempts", id)} {
		if dirExists(dir) {
			paths = append(paths, dir)
		}
	}
	for _, closeout := range idx.Closeouts[id] {
		paths = append(paths, closeout.AbsolutePath)
	}
	return paths
}

func (p purgePlan) empty() bool {
	return len(p.Tasks) == 0
}

func purgeAppendTombstones(vault string, plan purgePlan, actor string, now time.Time) error {
	if len(plan.tombstones) == 0 {
		return nil
	}
	seen := map[string]bool{}
	for _, id := range readPurgedIDs(vault) {
		seen[id] = true
	}
	var b strings.Builder
	for _, t := range plan.tombstones {
		if seen[t.id] {
			continue
		}
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\t%s\t%s\n", t.id, purgeOneLine(t.title), t.cancelledAt, now.UTC().Format(time.RFC3339), purgeOneLine(actor), purgeOneLine(t.reason))
	}
	if b.Len() == 0 {
		return nil
	}
	if err := ensureDir(archiveRoot(vault)); err != nil {
		return err
	}
	file, err := os.OpenFile(purgeTombstonePath(vault), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := file.WriteString(b.String()); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

// applyPurge writes the plan. Tombstones go first so a purge that stops half
// way still keeps the IDs reserved. It returns the files it removed that the
// vault snapshot does not cover (evidence, attempts).
func applyPurge(vault string, plan purgePlan, actor string, now time.Time) ([]string, error) {
	if err := purgeAppendTombstones(vault, plan, actor, now); err != nil {
		return nil, err
	}
	stamp := now.UTC().Format(time.RFC3339)
	for _, edit := range plan.LinkEdits {
		if _, _, err := mutateV7DocumentLocked(edit.Path, v7FrontmatterOrder["task"], func(data map[string]any, body string) (map[string]any, string, bool, error) {
			if !scrubTaskLinks(data, plan.sets).any() {
				return data, body, false, nil
			}
			data["updated_at"], data["updated_by"] = stamp, actor
			return data, body, true, nil
		}); err != nil {
			return nil, err
		}
	}
	for _, rec := range plan.WavesTrimmed {
		if _, _, err := mutateV7DocumentLocked(rec.Path, v7FrontmatterOrder["wave"], func(data map[string]any, body string) (map[string]any, string, bool, error) {
			if !scrubWaveMembers(data, plan.sets.tasks) {
				return data, body, false, nil
			}
			data["updated_at"], data["updated_by"] = stamp, actor
			return data, body, true, nil
		}); err != nil {
			return nil, err
		}
	}
	for _, rec := range plan.GatesScrubbed {
		if _, _, err := mutateV7DocumentLocked(rec.Path, v7FrontmatterOrder["gate"], func(data map[string]any, body string) (map[string]any, string, bool, error) {
			if !scrubGateLinks(data, plan.sets.tasks) {
				return data, body, false, nil
			}
			data["updated_at"], data["updated_by"] = stamp, actor
			return data, body, true, nil
		}); err != nil {
			return nil, err
		}
	}
	var removedExtra []string
	for _, group := range [][]purgeRecord{plan.Escalations, plan.Gates, plan.Waves, plan.Tasks} {
		for _, rec := range group {
			if err := os.Remove(rec.Path); err != nil && !os.IsNotExist(err) {
				return removedExtra, err
			}
			invalidateCachedNote(rec.Path)
		}
	}
	for _, path := range plan.Extra {
		files := []string{path}
		if dirExists(path) {
			files = filesUnder(path)
		}
		removedExtra = append(removedExtra, files...)
		if err := os.RemoveAll(path); err != nil {
			return removedExtra, err
		}
	}
	return removedExtra, nil
}

func filesUnder(dir string) []string {
	var files []string
	_ = filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			files = append(files, path)
		}
		return nil
	})
	return files
}

// refreshAfterPurge reruns the projections stop runs: epic managed blocks and
// dashboards, and task readiness for the open tasks that lost a dependency.
func refreshAfterPurge(vault string, plan purgePlan, actor string) error {
	disposeCachedNotes(vault)
	var open []string
	for _, edit := range plan.LinkEdits {
		if edit.Open {
			open = append(open, edit.ID)
		}
	}
	if len(open) > 0 {
		_, err := reconcileV7ControlProjections(vault, open, actor, "purge")
		return err
	}
	idx, err := loadV7Index(vault)
	if err != nil {
		return err
	}
	if _, err := reconcileV7EpicManagedBlocks(vault, idx); err != nil {
		return err
	}
	return buildV7Dashboards(vault, idx)
}

func purgeIssueKey(i Issue) string { return i.Code + "|" + i.Path + "|" + i.Message }

// purgeNewErrors are validation errors that were not there before the purge.
func purgeNewErrors(vault string, baseline map[string]bool) ([]Issue, error) {
	disposeCachedNotes(vault)
	errs, _, _, _, err := collectValidationIssues(vault, Args{"vault": vault})
	if err != nil {
		return nil, err
	}
	var fresh []Issue
	for _, current := range errs {
		if !baseline[purgeIssueKey(current)] {
			fresh = append(fresh, current)
		}
	}
	return fresh, nil
}

// gitDirtyPaths are the repo-relative paths git reports as modified or
// untracked under pathspec.
func gitDirtyPaths(repo, pathspec string) map[string]bool {
	out, err := exec.Command("git", "-C", repo, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all", "--", pathspec).Output()
	dirty := map[string]bool{}
	if err != nil {
		return dirty
	}
	for _, entry := range strings.Split(string(out), "\x00") {
		if len(entry) > 3 {
			dirty[entry[3:]] = true
		}
	}
	return dirty
}

func purgeCmd(args Args) error {
	vault, err := resolveVaultPath(args, false)
	if err != nil {
		return err
	}
	status := strings.ToLower(strings.TrimSpace(fallback(args.String("status"), "cancelled")))
	if status != "cancelled" {
		return tuskerError(errorInvalidArg, "purge deletes only cancelled tasks, not "+status+" ones",
			withHint("done work is history: `tusker archive` moves it aside; open work is cancelled first with `tusker stop <ID> --cancel --reason <why>`"))
	}
	olderThan := 0
	if raw := strings.TrimSpace(args.String("older-than")); raw != "" {
		if olderThan = atoiSafe(raw); olderThan < 0 || (olderThan == 0 && raw != "0") {
			return tuskerError(errorInvalidArg, "--older-than takes a number of days, got "+raw)
		}
	}
	dryRun := args.Bool("dry-run")
	actor := ""
	if !dryRun {
		if strings.TrimSpace(args.String("by")) == "" && strings.TrimSpace(args.String("actor")) == "" {
			return tuskerError(errorMissingArg, "purge requires --by <actor>", withHint("e.g. --by human:sarav; the actor is recorded in .tusker/archive/purged.tsv"))
		}
		if actor, err = v7AgentDefaultActor(args, "purge"); err != nil {
			return err
		}
		if err := ensureV7ControlMutation(vault, args); err != nil {
			return err
		}
	}
	idx, err := loadV7Index(vault)
	if err != nil {
		return err
	}
	archived, err := listArchivedNotes(vault)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	plan := planPurge(vault, idx, archived, olderThan, now, strings.TrimSpace(args.String("reason")))
	repo := v7RepoRoot(vault)
	rel := func(path string) string { return repoRelative(repo, path) }

	if dryRun || plan.empty() {
		return purgeReport(args, vault, plan, true, nil, nil, "", nil, nil)
	}

	// --force skips the before/after validation guard: it is most of a real run's time.
	force := args.Bool("force")
	baseline := map[string]bool{}
	if force {
		// no baseline: nothing is compared afterwards
	} else if errs, _, _, _, err := collectValidationIssues(vault, Args{"vault": vault}); err == nil {
		for _, current := range errs {
			baseline[purgeIssueKey(current)] = true
		}
	}
	before := vaultTrackedSnapshot(vault)
	dirty := gitDirtyPaths(repo, rel(vault))
	removedExtra, applyErr := applyPurge(vault, plan, actor, now)
	if applyErr == nil {
		applyErr = refreshAfterPurge(vault, plan, actor)
	}
	var fresh []Issue
	if applyErr == nil && !force {
		fresh, applyErr = purgeNewErrors(vault, baseline)
	}

	changedAbs := append(changedSince(vault, before), removedExtra...)
	var changed, deleted []string
	for _, path := range uniqueStrings(changedAbs) {
		if fileExists(path) {
			changed = append(changed, rel(path))
		} else {
			deleted = append(deleted, rel(path))
		}
	}
	sort.Strings(changed)
	sort.Strings(deleted)
	if applyErr == nil && len(fresh) > 0 {
		applyErr = tuskerError("PURGE_VALIDATION_FAILED", fmt.Sprintf("purge left %d validation errors it did not start with; nothing was committed", len(fresh)),
			withHint("inspect `tusker check`, then restore with `git checkout -- "+rel(vault)+"` for the tracked files (purged.tsv and untracked files need a manual look)"))
		for i, current := range fresh {
			if i == 10 {
				fmt.Fprintf(os.Stderr, "  +%d more\n", len(fresh)-10)
				break
			}
			fmt.Fprintln(os.Stderr, "  "+formatIssue(current))
		}
	}

	// Files someone else already had uncommitted are not ours to commit.
	var commitPaths, shared []string
	for _, path := range changed {
		if dirty[path] {
			shared = append(shared, path)
		} else {
			commitPaths = append(commitPaths, path)
		}
	}
	commitPaths = append(commitPaths, deleted...)
	var commit string
	if applyErr == nil && args.Bool("commit") {
		commit, applyErr = commitExplicitPaths(repo, commitPaths, fmt.Sprintf("Purge %d cancelled tasks and %d waves, %d gates, %d escalations (tusker purge)", len(plan.Tasks), len(plan.Waves), len(plan.Gates), len(plan.Escalations)))
	}
	return purgeReport(args, vault, plan, false, changed, deleted, commit, shared, applyErr)
}

func purgeCounts(plan purgePlan) string {
	return fmt.Sprintf("%d tasks, %d waves deleted (%d trimmed), %d gates deleted (%d trimmed), %d escalations, %d dependency edges removed, %d other links dropped",
		len(plan.Tasks), len(plan.Waves), len(plan.WavesTrimmed), len(plan.Gates), len(plan.GatesScrubbed), len(plan.Escalations), len(plan.Edges), purgeOtherLinks(plan))
}

func purgeOtherLinks(plan purgePlan) int {
	n := 0
	for _, edit := range plan.LinkEdits {
		n += edit.Contracts + len(edit.Gates)
		if edit.Wave != "" {
			n++
		}
		if edit.SupersededBy != "" {
			n++
		}
	}
	return n
}

func purgeReport(args Args, vault string, plan purgePlan, dryRun bool, changed, deleted []string, commit string, shared []string, runErr error) error {
	repo := v7RepoRoot(vault)
	if args.Bool("json") {
		emitJSON(map[string]any{
			"ok": runErr == nil, "dry_run": dryRun, "plan": plan,
			"counts":        map[string]int{"tasks": len(plan.Tasks), "waves_deleted": len(plan.Waves), "waves_trimmed": len(plan.WavesTrimmed), "gates_deleted": len(plan.Gates), "gates_trimmed": len(plan.GatesScrubbed), "escalations_deleted": len(plan.Escalations), "dependency_edges_removed": len(plan.Edges), "other_links_dropped": purgeOtherLinks(plan)},
			"changed_files": changed, "deleted_files": deleted, "left_uncommitted": shared, "commit": commit,
		})
		return afterResultEmitted(runErr)
	}
	if plan.empty() {
		fmt.Println("Nothing to purge: no cancelled task matches.")
		return runErr
	}
	verb := "Purged"
	if dryRun {
		verb = "Would purge"
	}
	fmt.Printf("%s %s", verb, purgeCounts(plan))
	if plan.OlderThan > 0 {
		fmt.Printf(" (cancelled %d+ days ago)", plan.OlderThan)
	}
	fmt.Println(".")
	if dryRun {
		sample := func(label string, recs []purgeRecord) {
			if len(recs) == 0 {
				return
			}
			fmt.Printf("%s (%d):\n", label, len(recs))
			for i, rec := range recs {
				if i == 5 && !args.Bool("verbose") {
					fmt.Printf("  +%d more (--verbose)\n", len(recs)-5)
					break
				}
				line := "  " + rec.ID
				if rec.Title != "" {
					line += "  " + truncateRunes(rec.Title, 70)
				}
				if rec.Why != "" {
					line += "  [" + rec.Why + "]"
				}
				fmt.Println(line)
			}
		}
		sample("tasks", plan.Tasks)
		sample("waves deleted", plan.Waves)
		sample("waves trimmed", plan.WavesTrimmed)
		sample("gates deleted", plan.Gates)
		sample("gates trimmed", plan.GatesScrubbed)
		sample("escalations deleted", plan.Escalations)
		if len(plan.Edges) > 0 {
			fmt.Printf("dependency edges removed (%d):\n", len(plan.Edges))
			for i, edge := range plan.Edges {
				if i == 5 && !args.Bool("verbose") {
					fmt.Printf("  +%d more (--verbose)\n", len(plan.Edges)-5)
					break
				}
				fmt.Printf("  %s -> %s\n", edge.From, edge.To)
			}
		}
		fmt.Println("Nothing written. Run with --by <actor> (and --commit) to purge.")
		return runErr
	}
	printPaths := func(label string, paths []string) {
		if len(paths) == 0 {
			return
		}
		fmt.Printf("%s %d files:\n", label, len(paths))
		for _, path := range paths {
			fmt.Println("  " + path)
		}
	}
	printPaths("Changed", changed)
	printPaths("Deleted", deleted)
	if len(shared) > 0 {
		fmt.Printf("%d changed files already had uncommitted edits from someone else and are left out of the commit:\n", len(shared))
		for _, path := range shared {
			fmt.Println("  " + path)
		}
	}
	switch {
	case runErr != nil:
	case commit != "":
		fmt.Printf("Committed %s. Tombstones: %s\n", commit, repoRelative(repo, purgeTombstonePath(vault)))
	default:
		fmt.Printf("Validation clean. Commit the paths above with explicit paths, or rerun with --commit. Tombstones: %s\n", repoRelative(repo, purgeTombstonePath(vault)))
	}
	return runErr
}
