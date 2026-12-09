package main

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// The "where are we" projection behind `tusker now` and the web Now screen.
// Both render the same builder, so the CLI and the UI never disagree.
//
// A unit is an epic or an open wave; each counts its own member tasks. A task
// is "running" (shown as in flight) when something recorded it as being worked
// on right now, in this order:
//  1. a live daemon run lease on it (run),
//  2. status in_progress (status),
//  3. an owner set by `tusker start` (claim): the task file's owner and
//     started_at, which `tusker done`/`stop` clear. A claim older than
//     nowStaleClaim is shown as stale, never as running: it is a start with no
//     done that nobody has touched for a day.
//  4. evidence of work that agents leave anyway: a recent commit, worktree or
//     task edit (commit, worktree, edit; see inflight.go).

const (
	nowRecentWindow = 24 * time.Hour
	nowStaleClaim   = 24 * time.Hour
	// A unit with only ready work counts as active while someone touched it
	// (edited, claimed or closed a task) in this window; older than that it is
	// idle and goes behind the inactive link.
	nowReadyWindow = 72 * time.Hour
)

type nowTask struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	State     string   `json:"state"` // running review ready blocked backlog done cancelled
	Priority  string   `json:"priority,omitempty"`
	Wave      string   `json:"wave,omitempty"`
	WaitsOn   []string `json:"waitsOn,omitempty"`   // unmet hard dependencies, any unit
	DependsOn []string `json:"dependsOn,omitempty"` // open dependencies inside this unit: graph edges
	Gates     []string `json:"gates,omitempty"`     // open human gates blocking the task
	Actor     string   `json:"actor,omitempty"`
	Since     string   `json:"since,omitempty"`
	Source    string   `json:"source,omitempty"` // run | status | claim | commit | worktree | edit
	Detail    string   `json:"detail,omitempty"` // the branch, worktree or editor behind Source
	Reason    string   `json:"reason,omitempty"` // why it is in flight, e.g. "commit 24m ago on dpr-0014c"
	Stale     bool     `json:"stale,omitempty"`  // a claim older than a day: not counted as running
	Epic      string   `json:"epic,omitempty"`
	UpdatedAt string   `json:"updatedAt,omitempty"`
	UpdatedBy string   `json:"updatedBy,omitempty"`
	ClosedAt  string   `json:"closedAt,omitempty"`
	ClosedBy  string   `json:"closedBy,omitempty"`
	Layer     int      `json:"layer"` // column in the open-task graph; -1 for closed tasks
	// Dormant: open, not ready/running/in review, untouched for
	// lifecycle.dormant_days. Views hide it behind one "N dormant" line.
	Dormant    bool   `json:"dormant,omitempty"`
	ParkReason string `json:"parkReason,omitempty"`
}

type nowRef struct {
	Task string `json:"task"`
	Gate string `json:"gate,omitempty"`
}

type nowNeeds struct {
	Gates   []nowRef `json:"gates"`
	Review  []string `json:"review"`
	Input   []string `json:"input"`
	Blocked int      `json:"blocked"`
}

type nowUnit struct {
	ID           string    `json:"id"`
	Kind         string    `json:"kind"` // epic | wave
	Title        string    `json:"title"`
	Status       string    `json:"status"`
	Total        int       `json:"total"` // cancelled work is not counted
	Done         int       `json:"done"`
	Review       int       `json:"review"`
	Running      int       `json:"running"`
	Ready        int       `json:"ready"`
	Blocked      int       `json:"blocked"`
	Backlog      int       `json:"backlog"`
	Cancelled    int       `json:"cancelled"`
	DoneRecently int       `json:"doneRecently"`
	RunningTasks []nowTask `json:"runningTasks"`
	StaleClaims  []nowTask `json:"staleClaims,omitempty"`
	LastDone     *nowTask  `json:"lastDone"`
	Touched      *nowTask  `json:"touched"` // open task edited most recently, when nothing is running
	Next         *nowTask  `json:"next"`
	Needs        nowNeeds  `json:"needs"`
	LastActivity string    `json:"lastActivity,omitempty"`
	// LastTouched is the newest write to any member task (= lastActivity),
	// named for the lifecycle tiers.
	LastTouched string `json:"lastTouched,omitempty"`
	Active      bool   `json:"active"`
	// Dormant counts open members hidden as dormant; they stay in Total.
	Dormant int `json:"dormant"`
	// Archived counts the epic's tasks moved to .tusker/archive; archived done
	// work stays in Done and Total so progress does not drop.
	Archived int `json:"archived"`
	// Landed is the unit's work that landed in the last day (closed, merged).
	Landed []nowLanded `json:"landed"`
}

type nowUnitDetail struct {
	nowUnit
	Tasks []nowTask `json:"tasks"` // dependency order, ties by ID
}

type nowView struct {
	Project  string    `json:"project"`
	At       string    `json:"at"`
	Units    []nowUnit `json:"units"`    // active, running first
	Inactive []nowUnit `json:"inactive"` // landed, idle, backlog-only
	// Dormant units: unfinished, nothing running, no member touched for
	// lifecycle.dormant_days (and, for an epic, nothing ready or in review).
	Dormant     []nowUnit `json:"dormant"`
	DormantDays int       `json:"dormantDays"`
	// DormantTasks counts dormant open tasks across every unit.
	DormantTasks int `json:"dormantTasks"`
	// InFlight is every task being worked on, newest evidence first; Landed is
	// what landed in the last day; NeedsYou is everything waiting on a person.
	InFlight    []nowTask   `json:"inFlight"`
	Landed      []nowLanded `json:"landed"`
	NeedsYou    []nowNeed   `json:"needsYou"`
	// NeedsYouLive counts live needs, one per task and category: the badge.
	NeedsYouLive int `json:"needsYouLive"`
	ActiveHours  int `json:"activeHours"`
}

type nowInput struct {
	Tasks  []Note
	Epics  []Note
	Waves  []Note
	Gates  []Note
	Runs   []RunStatus
	Now    time.Time
	closed map[string]bool
	// Vault resolves archived dependencies; Archived are archived tasks
	// (front matter) counted into their epic's progress.
	Vault     string
	Archived  []Note
	Lifecycle lifecycleConfig
	// Activity is the repo's git and working-tree evidence; ServeNeeds the
	// Inbox items (nil without a snapshot); Escalations the escalation notes.
	Activity    repoActivity
	ServeNeeds  []serveNeedItem
	Escalations []Note
}

func nowInputFromSnapshot(snap serveSnapshot, now time.Time) nowInput {
	in := nowInput{Tasks: snap.tasks, Epics: snap.epics, Waves: snap.waves, Gates: snap.gates, Runs: snap.runs, Now: now,
		ServeNeeds: append([]serveNeedItem{}, snap.needs...), Escalations: snap.escalations}
	return in.withVault(snap.project.VaultRoot)
}

// withVault adds the lifecycle config, the archive and the git activity of vault.
func (in nowInput) withVault(vault string) nowInput {
	in.Vault, in.Lifecycle = vault, loadLifecycleConfig(vault)
	if vault != "" {
		in.Activity = loadRepoActivity(vault, activityReadSince(in.Now, in.lifecycle()))
	}
	if vault != "" {
		if archived, err := listArchivedNotes(vault); err == nil {
			for _, note := range archived {
				if effectiveV7Kind(note.Data) == "task" {
					in.Archived = append(in.Archived, note)
				}
			}
		}
	}
	return in
}

// nowInputFromNotes is the same input without the runtime store, for commands
// that already hold the vault's notes.
func nowInputFromNotes(notes []Note, now time.Time) nowInput {
	in := nowInput{Now: now}
	for _, note := range notes {
		switch effectiveV7Kind(note.Data) {
		case "task":
			in.Tasks = append(in.Tasks, note)
		case "epic":
			in.Epics = append(in.Epics, note)
		case "wave":
			in.Waves = append(in.Waves, note)
		case "gate":
			in.Gates = append(in.Gates, note)
		case "escalation":
			in.Escalations = append(in.Escalations, note)
		}
	}
	return in.withVault(vaultRootOfNotes(notes))
}

// nowProgressLines is the short progress block `tusker show <EPIC>` prints
// above the epic document.
func nowProgressLines(detail nowUnitDetail, now time.Time) string {
	var b strings.Builder
	parts := []string{fmt.Sprintf("%d/%d done", detail.Done, detail.Total)}
	for _, part := range []struct {
		n    int
		name string
	}{{detail.Running, "running"}, {detail.Review, "in review"}, {detail.Ready, "ready"}, {detail.Blocked, "blocked"}, {detail.Backlog, "backlog"}, {detail.Cancelled, "cancelled"}} {
		if part.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", part.n, part.name))
		}
	}
	fmt.Fprintf(&b, "Progress: %s %s\n", nowBar(detail.Done, detail.Total, 20), strings.Join(parts, ", "))
	fmt.Fprintf(&b, "In flight: %s\n", nowRunningLine(detail.nowUnit, now))
	if len(detail.Landed) > 0 {
		fmt.Fprintf(&b, "Landed today: %s\n", nowLandedList(detail.Landed, now, 4))
	}
	if detail.Next != nil {
		fmt.Fprintf(&b, "Next:     %s %s\n", detail.Next.ID, detail.Next.Title)
	} else {
		b.WriteString("Next:     none pickable\n")
	}
	if needs := nowNeedsLine(detail.Needs); needs != "nothing" {
		fmt.Fprintf(&b, "Needs you: %s\n", needs)
	}
	fmt.Fprintf(&b, "(tusker now %s lists the tasks in dependency order)\n\n", detail.ID)
	return b.String()
}

func nowParseTime(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, value); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func nowRawStatus(task Note) string {
	return strings.ToLower(strings.TrimSpace(stringField(task.Data, "status")))
}

func nowTaskClosed(status string) bool {
	switch status {
	case "done", "closed", "cancelled", "canceled", "superseded":
		return true
	}
	return false
}

func nowPriorityRank(priority string) int {
	priority = strings.ToLower(strings.TrimSpace(priority))
	if len(priority) == 2 && priority[0] == 'p' && priority[1] >= '0' && priority[1] <= '9' {
		return int(priority[1] - '0')
	}
	return 9
}

// nowRunning applies the three running signals in order.
func nowRunning(task Note, runs map[string]RunStatus, now time.Time) (actor, since, source string, stale, ok bool) {
	id := stringField(task.Data, "id")
	status := nowRawStatus(task)
	if nowTaskClosed(status) || status == "review" {
		return "", "", "", false, false
	}
	if run, found := runs[id]; found && runConsumesDispatchCapacity(run) {
		return firstNonEmpty(run.LeaseOwner, run.RunnerProfile, run.Runner), firstNonEmpty(run.StartedAt, run.FirstEventAt), "run", false, true
	}
	owner := strings.TrimSpace(stringField(task.Data, "owner"))
	started := strings.TrimSpace(stringField(task.Data, "started_at"))
	switch {
	case status == "in_progress":
		actor, source = firstNonEmpty(owner, stringField(task.Data, "updated_by")), "status"
		since = firstNonEmpty(started, stringField(task.Data, "updated_at"))
	case owner != "":
		actor, since, source = owner, started, "claim"
	default:
		return "", "", "", false, false
	}
	if t, parsed := nowParseTime(since); parsed && now.Sub(t) > nowStaleClaim {
		stale = true
	}
	return actor, since, source, stale, true
}

// nowEdges returns a task's dependencies and the subset that is unmet.
func nowDependencies(task Note, idx v7Index) (all, unmet []string) {
	for _, edge := range v7TaskDependencyEdges(task, idx) {
		all = append(all, edge.ID)
		if edge.Hardness != v7DependencyHardnessHard {
			continue
		}
		dep, exists := idx.dependencyTask(edge.ID)
		if !v7DependencySatisfiedForReadiness(edge, dep, exists) {
			unmet = append(unmet, edge.ID)
		}
	}
	return all, unmet
}

// nowClassify builds the per-task rows for every task once.
func nowClassify(in nowInput, ev activityEvidence) map[string]*nowTask {
	idx := v7Index{Tasks: map[string]Note{}, archive: newV7ArchiveLookup(in.Vault)}
	for _, task := range in.Tasks {
		idx.Tasks[stringField(task.Data, "id")] = task
	}
	cfg := in.lifecycle()
	runs := serveRunsByTask(in.Runs)
	waveOf := map[string]string{}
	for _, wave := range in.Waves {
		if strings.EqualFold(stringField(wave.Data, "status"), "landed") {
			continue
		}
		for _, id := range normalizeList(wave.Data["members"]) {
			waveOf[id] = stringField(wave.Data, "id")
		}
	}
	out := make(map[string]*nowTask, len(in.Tasks))
	for _, task := range in.Tasks {
		id := stringField(task.Data, "id")
		if id == "" {
			continue
		}
		status := nowRawStatus(task)
		row := &nowTask{ID: id, Title: stringField(task.Data, "title"), Priority: stringField(task.Data, "priority"), Wave: waveOf[id], UpdatedAt: stringField(task.Data, "updated_at"), UpdatedBy: stringField(task.Data, "updated_by"), Layer: -1,
			Epic: strings.ToUpper(firstNonEmpty(wikiTarget(task.Data["epic"]), v7EpicFromTaskID(id)))}
		all, unmet := nowDependencies(task, idx)
		row.DependsOn = all
		for _, gate := range in.Gates {
			if strings.EqualFold(stringField(gate.Data, "status"), "open") && serveHumanOwner(stringField(gate.Data, "owner")) && serveGateBlocksTask(gate, id) {
				row.Gates = append(row.Gates, stringField(gate.Data, "id"))
			}
		}
		switch status {
		case "done", "closed":
			row.State = "done"
			row.ClosedAt, row.ClosedBy = stringField(task.Data, "closed_at"), stringField(task.Data, "closed_by")
		case "cancelled", "canceled", "superseded":
			row.State = "cancelled"
		default:
			if actor, since, source, stale, ok := nowRunning(task, runs, in.Now); ok {
				row.Actor, row.Since, row.Source, row.Stale = actor, since, source, stale
			}
			if evidence := ev.byTask[strings.ToUpper(id)]; (row.Source == "" || row.Stale) && len(evidence) > 0 {
				best := evidence[0]
				row.Source, row.Detail, row.Actor, row.Stale = best.Source, best.Detail, best.Actor, false
				row.Since = best.At.UTC().Format(time.RFC3339)
			}
			if row.Source != "" && !row.Stale {
				row.Reason = nowEvidenceText(row.Source, row.Detail, row.Actor, row.Since, in.Now)
			}
			switch {
			case row.Source != "" && !row.Stale:
				row.State = "running"
			case status == "review":
				row.State = "review"
			case len(unmet) > 0 || status == "blocked":
				row.State = "blocked"
				row.WaitsOn = unmet
			case (status == "ready" || status == "rework") && len(row.Gates) == 0 &&
				!strings.Contains(strings.ToLower(stringField(task.Data, "readiness")), "held"):
				row.State = "ready"
			default:
				row.State = "backlog"
			}
			row.Dormant = row.State != "running" && taskDormant(task.Data, in.Now, cfg)
			if status == "idea" {
				row.ParkReason = stringField(task.Data, "park_reason")
			}
		}
		out[id] = row
	}
	return out
}

func nowMembers(in nowInput, kind, id string, byID map[string]*nowTask) []*nowTask {
	var members []*nowTask
	switch kind {
	case "wave":
		for _, wave := range in.Waves {
			if stringField(wave.Data, "id") != id {
				continue
			}
			for _, taskID := range normalizeList(wave.Data["members"]) {
				if row, ok := byID[taskID]; ok {
					members = append(members, row)
				}
			}
		}
	default:
		for _, task := range in.Tasks {
			if row, ok := byID[stringField(task.Data, "id")]; ok && strings.EqualFold(wikiTarget(task.Data["epic"]), id) {
				members = append(members, row)
			}
		}
	}
	sort.Slice(members, func(i, j int) bool { return members[i].ID < members[j].ID })
	return members
}

// nowOrder returns the unit's tasks in dependency order, ties by ID, and
// assigns each open task its graph column. Cycles fall to the end by ID.
func nowOrder(members []*nowTask) []nowTask {
	inUnit := map[string]*nowTask{}
	for _, row := range members {
		inUnit[row.ID] = row
	}
	remaining := map[string]int{}
	dependents := map[string][]string{}
	for _, row := range members {
		for _, dep := range row.DependsOn {
			if _, ok := inUnit[dep]; ok && dep != row.ID {
				remaining[row.ID]++
				dependents[dep] = append(dependents[dep], row.ID)
			}
		}
	}
	var ordered []nowTask
	placed := map[string]bool{}
	for len(placed) < len(members) {
		var ready []string
		for _, row := range members {
			if !placed[row.ID] && remaining[row.ID] == 0 {
				ready = append(ready, row.ID)
			}
		}
		if len(ready) == 0 { // a dependency cycle: release the smallest ID to make progress
			for _, row := range members {
				if !placed[row.ID] {
					ready = append(ready, row.ID)
					break
				}
			}
		}
		sort.Strings(ready)
		for _, id := range ready {
			placed[id] = true
			ordered = append(ordered, *inUnit[id])
			for _, next := range dependents[id] {
				remaining[next]--
			}
		}
	}
	open := func(row *nowTask) bool { return row.State != "done" && row.State != "cancelled" }
	// Graph columns: longest chain of open dependencies, so done work leaves no gap.
	column := map[string]int{}
	for i := range ordered {
		row := &ordered[i]
		if !open(row) {
			continue
		}
		var edges []string
		for _, dep := range row.DependsOn {
			if d, ok := inUnit[dep]; ok && open(d) && dep != row.ID {
				edges = append(edges, dep)
				if c := column[dep]; c+1 > column[row.ID] {
					column[row.ID] = c + 1
				}
			}
		}
		row.Layer = column[row.ID]
		row.DependsOn = edges
	}
	for i := range ordered {
		if !open(&ordered[i]) {
			ordered[i].DependsOn = nil
		}
	}
	return ordered
}

func nowSummarize(in nowInput, kind, id, title, status string, members []*nowTask) nowUnit {
	unit := nowUnit{ID: id, Kind: kind, Title: title, Status: status, RunningTasks: []nowTask{}, Landed: []nowLanded{}, Needs: nowNeeds{Gates: []nowRef{}, Review: []string{}, Input: []string{}}}
	terminal := nowUnitTerminal(kind, status)
	var latest time.Time
	var lastDone, next, touched *nowTask
	touch := func(value string) {
		if t, ok := nowParseTime(value); ok && t.After(latest) {
			latest = t
			unit.LastActivity = t.UTC().Format(time.RFC3339)
		}
	}
	for _, row := range members {
		row := *row
		if row.Dormant {
			unit.Dormant++
			unit.Total++
			touch(row.UpdatedAt)
			continue
		}
		switch row.State {
		case "cancelled":
			unit.Cancelled++
			continue
		case "done":
			unit.Done++
			if t, ok := nowParseTime(row.ClosedAt); ok {
				touch(row.ClosedAt)
				if in.Now.Sub(t) <= nowRecentWindow {
					unit.DoneRecently++
				}
				if lastDone == nil || row.ClosedAt > lastDone.ClosedAt {
					snapshot := row
					lastDone = &snapshot
				}
			}
		case "running":
			unit.Running++
			touch(row.Since)
			unit.RunningTasks = append(unit.RunningTasks, row)
		case "review":
			unit.Review++
			unit.Needs.Review = append(unit.Needs.Review, row.ID)
		case "blocked":
			unit.Blocked++
		case "ready":
			unit.Ready++
			if next == nil || nowPriorityRank(row.Priority) < nowPriorityRank(next.Priority) {
				snapshot := row
				next = &snapshot
			}
		default:
			unit.Backlog++
		}
		unit.Total++
		touch(row.UpdatedAt)
		if row.State != "done" && (touched == nil || row.UpdatedAt > touched.UpdatedAt) {
			snapshot := row
			touched = &snapshot
		}
		if row.Stale {
			unit.StaleClaims = append(unit.StaleClaims, row)
		}
		for _, gate := range row.Gates {
			unit.Needs.Gates = append(unit.Needs.Gates, nowRef{Task: row.ID, Gate: gate})
		}
	}
	unit.Needs.Blocked = unit.Blocked
	unit.LastDone, unit.Next = lastDone, next
	if unit.Running == 0 && touched != nil {
		if t, ok := nowParseTime(touched.UpdatedAt); ok && in.Now.Sub(t) <= nowRecentWindow {
			unit.Touched = touched
		}
	}
	if kind == "epic" {
		for _, task := range in.Archived {
			epic := strings.ToUpper(firstNonEmpty(wikiTarget(task.Data["epic"]), v7EpicFromTaskID(stringField(task.Data, "id"))))
			if !strings.EqualFold(epic, id) {
				continue
			}
			unit.Archived++
			switch nowRawStatus(task) {
			case "done", "closed":
				unit.Done++
				unit.Total++
			default:
				unit.Cancelled++
			}
		}
	}
	sort.Slice(unit.RunningTasks, func(i, j int) bool { return unit.RunningTasks[i].Since > unit.RunningTasks[j].Since })
	recent := !latest.IsZero() && in.Now.Sub(latest) <= nowReadyWindow
	unit.Active = unit.Running > 0 || unit.DoneRecently > 0 || (!terminal && unit.Ready > 0 && recent)
	unit.LastTouched = unit.LastActivity
	return unit
}

func (in nowInput) lifecycle() lifecycleConfig {
	if in.Lifecycle.DormantDays <= 0 {
		return defaultLifecycleConfig()
	}
	return in.Lifecycle
}

// nowUnitDormant: an unfinished unit with nothing running and no member
// touched within dormant_days. An epic with ready or in-review work is never
// dormant (those tasks are active however old); a wave is dormant on age alone.
func nowUnitDormant(in nowInput, unit nowUnit) bool {
	if unit.Running > 0 || nowUnitTerminal(unit.Kind, unit.Status) {
		return false
	}
	if unit.Kind != "wave" && (unit.Ready > 0 || unit.Review > 0) {
		return false
	}
	if unit.Total-unit.Done == 0 {
		return false // finished work is inactive, not dormant
	}
	last, ok := nowParseTime(unit.LastActivity)
	return !ok || in.Now.Sub(last) >= in.lifecycle().dormantAfter()
}

func nowUnitTerminal(kind, status string) bool {
	status = strings.ToLower(strings.TrimSpace(status))
	if kind == "wave" {
		return status == "landed" || status == "cancelled" || status == "discarded"
	}
	switch status {
	case "done", "closed", "archived", "cancelled", "superseded", "landed":
		return true
	}
	return false
}

func nowUnitDefs(in nowInput) []struct{ kind, id, title, status string } {
	var defs []struct{ kind, id, title, status string }
	seen := map[string]bool{}
	for _, epic := range in.Epics {
		id := stringField(epic.Data, "id")
		if id != "" {
			seen[strings.ToUpper(id)] = true
			defs = append(defs, struct{ kind, id, title, status string }{"epic", id, stringField(epic.Data, "title"), stringField(epic.Data, "status")})
		}
	}
	for _, task := range in.Tasks { // epics that only exist as a task field still group their tasks
		if id := strings.ToUpper(wikiTarget(task.Data["epic"])); id != "" && !seen[id] {
			seen[id] = true
			defs = append(defs, struct{ kind, id, title, status string }{"epic", id, id, ""})
		}
	}
	for _, wave := range in.Waves {
		if id := stringField(wave.Data, "id"); id != "" {
			defs = append(defs, struct{ kind, id, title, status string }{"wave", id, stringField(wave.Data, "title"), stringField(wave.Data, "status")})
		}
	}
	return defs
}

// buildNowView splits every epic and wave into active and inactive, and lists
// what is in flight, what landed today and what needs a person.
func buildNowView(in nowInput, project string) nowView {
	ev := collectActivityEvidence(in.Tasks, in.Activity, in.Now, in.lifecycle())
	byID := nowClassify(in, ev)
	view := nowView{Project: project, At: in.Now.UTC().Format(time.RFC3339), Units: []nowUnit{}, Inactive: []nowUnit{}, Dormant: []nowUnit{}, DormantDays: in.lifecycle().DormantDays,
		InFlight: []nowTask{}, Landed: []nowLanded{}, NeedsYou: buildNowNeeds(in), ActiveHours: int(in.lifecycle().activeWindow() / time.Hour)}
	view.NeedsYouLive = nowNeedsLiveCount(view.NeedsYou)
	for _, row := range byID {
		if row.Dormant {
			view.DormantTasks++
		}
		if row.State == "running" {
			view.InFlight = append(view.InFlight, *row)
		}
	}
	sort.Slice(view.InFlight, func(i, j int) bool {
		if view.InFlight[i].Since != view.InFlight[j].Since {
			return view.InFlight[i].Since > view.InFlight[j].Since
		}
		return view.InFlight[i].ID < view.InFlight[j].ID
	})
	for _, row := range ev.landed {
		row.Reason = nowLandedText(row, in.Now)
		view.Landed = append(view.Landed, row)
	}
	for _, def := range nowUnitDefs(in) {
		members := nowMembers(in, def.kind, def.id, byID)
		if len(members) == 0 {
			continue
		}
		unit := nowSummarize(in, def.kind, def.id, def.title, def.status, members)
		unit.Landed = nowUnitLanded(view.Landed, members)
		if len(unit.Landed) > 0 && !nowUnitTerminal(unit.Kind, unit.Status) {
			unit.Active = true
		}
		switch {
		case unit.Active:
			view.Units = append(view.Units, unit)
		case nowUnitDormant(in, unit):
			view.Dormant = append(view.Dormant, unit)
		default:
			view.Inactive = append(view.Inactive, unit)
		}
	}
	sort.SliceStable(view.Units, func(i, j int) bool {
		a, b := view.Units[i], view.Units[j]
		if (a.Running > 0) != (b.Running > 0) {
			return a.Running > 0
		}
		if (a.DoneRecently > 0) != (b.DoneRecently > 0) {
			return a.DoneRecently > 0
		}
		if a.LastActivity != b.LastActivity {
			return a.LastActivity > b.LastActivity
		}
		return a.ID < b.ID
	})
	sort.SliceStable(view.Inactive, func(i, j int) bool { return view.Inactive[i].ID < view.Inactive[j].ID })
	sort.SliceStable(view.Dormant, func(i, j int) bool { return view.Dormant[i].ID < view.Dormant[j].ID })
	return view
}

// nowUnitLanded is the landed rows that belong to the unit's members.
func nowUnitLanded(landed []nowLanded, members []*nowTask) []nowLanded {
	out := []nowLanded{}
	in := map[string]bool{}
	for _, row := range members {
		in[strings.ToUpper(row.ID)] = true
	}
	for _, row := range landed {
		if in[strings.ToUpper(row.ID)] {
			out = append(out, row)
		}
	}
	return out
}

// buildNowUnit is one epic or wave with its tasks in dependency order.
func buildNowUnit(in nowInput, id string) (nowUnitDetail, bool) {
	ev := collectActivityEvidence(in.Tasks, in.Activity, in.Now, in.lifecycle())
	byID := nowClassify(in, ev)
	for _, def := range nowUnitDefs(in) {
		if !strings.EqualFold(def.id, id) {
			continue
		}
		members := nowMembers(in, def.kind, def.id, byID)
		unit := nowSummarize(in, def.kind, def.id, def.title, def.status, members)
		unit.Landed = []nowLanded{}
		for _, row := range nowUnitLanded(ev.landed, members) {
			row.Reason = nowLandedText(row, in.Now)
			unit.Landed = append(unit.Landed, row)
		}
		return nowUnitDetail{nowUnit: unit, Tasks: nowOrder(members)}, true
	}
	return nowUnitDetail{}, false
}

// ---- text output --------------------------------------------------------

func nowAgo(value string, now time.Time) string {
	t, ok := nowParseTime(value)
	if !ok {
		return "?"
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

func nowShort(text string, max int) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= max {
		return string(runes)
	}
	return string(runes[:max-1]) + "…"
}

func nowBar(done, total, width int) string {
	if total <= 0 {
		return strings.Repeat("░", width)
	}
	filled := done * width / total
	if done > 0 && filled == 0 {
		filled = 1
	}
	return strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
}

func nowNeedsLine(n nowNeeds) string {
	var parts []string
	if len(n.Gates) > 0 {
		parts = append(parts, fmt.Sprintf("%d gate%s (%s)", len(n.Gates), plural(len(n.Gates)), nowRefIDs(n.Gates, 2)))
	}
	if len(n.Review) > 0 {
		parts = append(parts, fmt.Sprintf("%d in review (%s)", len(n.Review), nowListIDs(n.Review, 3)))
	}
	if n.Blocked > 0 {
		parts = append(parts, fmt.Sprintf("%d blocked", n.Blocked))
	}
	if len(parts) == 0 {
		return "nothing"
	}
	return strings.Join(parts, ", ")
}

func nowListIDs(ids []string, limit int) string {
	if len(ids) <= limit {
		return strings.Join(ids, " ")
	}
	return strings.Join(ids[:limit], " ") + fmt.Sprintf(" +%d", len(ids)-limit)
}

func nowRefIDs(refs []nowRef, limit int) string {
	ids := make([]string, 0, len(refs))
	for _, ref := range refs {
		ids = append(ids, ref.Gate)
	}
	return nowListIDs(ids, limit)
}

// nowInFlightReason is the task's evidence line at render time.
func nowInFlightReason(task nowTask, now time.Time) string {
	return nowEvidenceText(task.Source, task.Detail, task.Actor, task.Since, now)
}

// nowInFlightList is "DPR-T-0014 (commit 24m ago on dpr-0014c), …", at most
// limit tasks.
func nowInFlightList(tasks []nowTask, now time.Time, limit int) string {
	var parts []string
	for i, task := range tasks {
		if i == limit {
			parts = append(parts, fmt.Sprintf("+%d more", len(tasks)-limit))
			break
		}
		parts = append(parts, fmt.Sprintf("%s (%s)", task.ID, nowInFlightReason(task, now)))
	}
	return strings.Join(parts, ", ")
}

func nowLandedList(rows []nowLanded, now time.Time, limit int) string {
	var parts []string
	for i, row := range rows {
		if i == limit {
			parts = append(parts, fmt.Sprintf("+%d more", len(rows)-limit))
			break
		}
		parts = append(parts, fmt.Sprintf("%s (%s)", row.ID, nowLandedText(row, now)))
	}
	return strings.Join(parts, ", ")
}

func nowRunningLine(unit nowUnit, now time.Time) string {
	if len(unit.RunningTasks) == 0 {
		if len(unit.StaleClaims) > 0 {
			stale := unit.StaleClaims[0]
			return fmt.Sprintf("none (stale claim: %s by %s, %s)", stale.ID, nowActor(stale.Actor), nowAgo(stale.Since, now))
		}
		if unit.Touched != nil {
			return fmt.Sprintf("none (last touched %s by %s, %s)", unit.Touched.ID, nowActor(unit.Touched.UpdatedBy), nowAgo(unit.Touched.UpdatedAt, now))
		}
		return "none"
	}
	var parts []string
	for _, task := range unit.RunningTasks {
		parts = append(parts, fmt.Sprintf("%s %s (%s)", task.ID, nowShort(task.Title, 40), nowInFlightReason(task, now)))
	}
	return strings.Join(parts, "; ")
}

func nowActor(actor string) string {
	if actor == "" {
		return "unknown"
	}
	return actor
}

func renderNowText(view nowView, now time.Time, all bool) string {
	return renderNowTextMode(view, now, all, false)
}

// renderNowTextMode: all lists inactive and dormant units; dormant lists the
// dormant ones only.
func renderNowTextMode(view nowView, now time.Time, all, dormant bool) string {
	if dormant && !all {
		var b strings.Builder
		fmt.Fprintf(&b, "Dormant · %s · %d units, %d tasks untouched %d+ days\n", view.Project, len(view.Dormant), view.DormantTasks, view.DormantDays)
		for _, unit := range view.Dormant {
			fmt.Fprintf(&b, "dormant  %-7s %d/%d  last touched %s  %s\n", unit.ID, unit.Done, unit.Total, nowAgo(unit.LastTouched, now), nowShort(unit.Title, 56))
		}
		if view.DormantTasks > 0 {
			b.WriteString("(tusker now <EPIC|W-ID> --dormant lists a unit's dormant tasks; tusker list --dormant lists them all)\n")
		}
		return b.String()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Now · %s · %d in flight · %d landed today · %d need you · %d active units, %d inactive\n",
		view.Project, len(view.InFlight), len(view.Landed), view.NeedsYouLive, len(view.Units), len(view.Inactive))
	const maxCards = 12
	shown := view.Units
	if !all && len(shown) > maxCards {
		shown = shown[:maxCards]
	}
	for _, unit := range shown {
		review := ""
		if unit.Review > 0 {
			review = fmt.Sprintf(" +%d review", unit.Review)
		}
		if unit.Dormant > 0 {
			review += fmt.Sprintf(" ·%d dormant", unit.Dormant)
		}
		fmt.Fprintf(&b, "%-7s %s %d/%d%s  %s\n", unit.ID, nowBar(unit.Done, unit.Total, 10), unit.Done, unit.Total, review, nowShort(unit.Title, 50))
		line := "  in flight: none"
		if len(unit.RunningTasks) > 0 {
			line = "  in flight: " + nowInFlightList(unit.RunningTasks, now, 4)
		} else if running := nowRunningLine(unit, now); running != "none" {
			line += strings.TrimPrefix(running, "none")
		}
		if unit.LastDone != nil {
			line += " | last: " + unit.LastDone.ID + " " + nowAgo(unit.LastDone.ClosedAt, now)
		}
		if unit.Next != nil {
			line += " | next: " + unit.Next.ID + " " + nowShort(unit.Next.Title, 36)
		} else {
			line += " | next: none"
		}
		fmt.Fprintln(&b, line)
		if len(unit.Landed) > 0 {
			fmt.Fprintf(&b, "  landed today: %s\n", nowLandedList(unit.Landed, now, 4))
		}
		if needs := nowNeedsLine(unit.Needs); needs != "nothing" {
			fmt.Fprintf(&b, "  needs you: %s\n", needs)
		}
	}
	if hidden := len(view.Units) - len(shown); hidden > 0 {
		fmt.Fprintf(&b, "(+%d more active; --all)\n", hidden)
	}
	var live []nowNeed
	dormantNeeds := 0
	for _, need := range view.NeedsYou {
		if need.Dormant && !all {
			dormantNeeds++
			continue
		}
		live = append(live, need)
	}
	if len(live) > 0 || dormantNeeds > 0 {
		const maxNeeds = 6
		fmt.Fprintf(&b, "Needs you (%d):\n", view.NeedsYouLive)
		for i, need := range live {
			if i == maxNeeds && !all {
				fmt.Fprintf(&b, "  +%d more (tusker now --all)\n", len(live)-maxNeeds)
				break
			}
			fmt.Fprintf(&b, "  %-10s %-11s %s\n", need.Kind, firstNonEmpty(need.TaskID, need.GateID), nowShort(need.Need, 96))
		}
		if dormantNeeds > 0 {
			fmt.Fprintf(&b, "  %d dormant (reviews and escalations untouched %d+ days); --all lists them\n", dormantNeeds, view.DormantDays)
		}
	}
	if all {
		for _, unit := range view.Inactive {
			fmt.Fprintf(&b, "inactive  %-7s %d/%d  %s\n", unit.ID, unit.Done, unit.Total, nowShort(unit.Title, 60))
		}
		for _, unit := range view.Dormant {
			fmt.Fprintf(&b, "dormant   %-7s %d/%d  last touched %s  %s\n", unit.ID, unit.Done, unit.Total, nowAgo(unit.LastTouched, now), nowShort(unit.Title, 48))
		}
	} else {
		if len(view.Inactive) > 0 {
			fmt.Fprintf(&b, "%d inactive (landed, idle 3+ days, backlog-only); --all lists them\n", len(view.Inactive))
		}
		if len(view.Dormant) > 0 || view.DormantTasks > 0 {
			fmt.Fprintf(&b, "%d dormant units, %d dormant tasks (open, untouched %d+ days); --dormant lists them\n", len(view.Dormant), view.DormantTasks, view.DormantDays)
		}
	}
	return b.String()
}

func renderNowUnitText(detail nowUnitDetail, now time.Time, all bool) string {
	return renderNowUnitTextMode(detail, now, all, false)
}

func renderNowUnitTextMode(detail nowUnitDetail, now time.Time, all, dormant bool) string {
	var b strings.Builder
	review := ""
	if detail.Review > 0 {
		review = fmt.Sprintf(", %d in review", detail.Review)
	}
	fmt.Fprintf(&b, "%s %s · %d/%d done%s · %s\n", detail.ID, detail.Title, detail.Done, detail.Total, review, detail.Kind)
	fmt.Fprintf(&b, "in flight: %s\n", nowRunningLine(detail.nowUnit, now))
	if len(detail.Landed) > 0 {
		fmt.Fprintf(&b, "landed today: %s\n", nowLandedList(detail.Landed, now, 6))
	}
	if detail.Next != nil {
		fmt.Fprintf(&b, "next:    %s %s\n", detail.Next.ID, detail.Next.Title)
	}
	if needs := nowNeedsLine(detail.Needs); needs != "nothing" {
		fmt.Fprintf(&b, "needs you: %s\n", needs)
	}
	b.WriteString("\n")
	done, hiddenDormant := 0, 0
	for _, task := range detail.Tasks {
		if !all && (task.State == "done" || task.State == "cancelled") {
			done++
			continue
		}
		if task.Dormant && !all && !dormant {
			hiddenDormant++
			continue
		}
		if dormant && !all && !task.Dormant {
			continue
		}
		line := fmt.Sprintf("%-9s %-11s %s", task.State, task.ID, nowShort(task.Title, 62))
		switch {
		case task.State == "running":
			line += "  [" + nowInFlightReason(task, now) + "]"
		case len(task.WaitsOn) > 0:
			line += "  waits on " + strings.Join(task.WaitsOn, ", ")
		case len(task.Gates) > 0:
			line += "  gate " + strings.Join(task.Gates, ", ")
		}
		if task.Dormant {
			line += "  [dormant, touched " + nowAgo(task.UpdatedAt, now) + "]"
		}
		if task.ParkReason != "" {
			line += "  parked: " + nowShort(task.ParkReason, 60)
		}
		fmt.Fprintln(&b, line)
	}
	if hiddenDormant > 0 {
		fmt.Fprintf(&b, "%d dormant (open, untouched 14+ days by default), hidden (--dormant lists them)\n", hiddenDormant)
	}
	if done > 0 {
		fmt.Fprintf(&b, "%d done or cancelled, hidden (--all lists them)\n", done)
	}
	if detail.Archived > 0 {
		fmt.Fprintf(&b, "%d archived (tusker list --archived --epic %s)\n", detail.Archived, detail.ID)
	}
	return b.String()
}
