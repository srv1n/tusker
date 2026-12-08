package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// lifecycleFixtureVault is a bootstrapped vault with hand-written task and
// wave records; ages are relative to now.
func lifecycleFixtureVault(t *testing.T) string {
	t.Helper()
	t.Setenv("TUSKER_STATE_ROOT", filepath.Join(t.TempDir(), "state"))
	vault := filepath.Join(t.TempDir(), "vault")
	if err := bootstrap(Args{"vault": vault, "quiet": "true"}); err != nil {
		t.Fatal(err)
	}
	return vault
}

func daysAgo(days int) string {
	return time.Now().UTC().Add(-time.Duration(days) * 24 * time.Hour).Format(time.RFC3339)
}

func writeLifecycleTask(t *testing.T, vault, id, status string, touchedDaysAgo int, extra string) {
	t.Helper()
	closed := ""
	if lifecycleTerminalStatus(status) {
		closed = fmt.Sprintf("closed_at: %q\n", daysAgo(touchedDaysAgo))
	}
	content := fmt.Sprintf("---\nschema: \"tusker.task/v7\"\nkind: \"task\"\nid: %q\nproject: \"vault\"\ntitle: \"Task %s\"\nepic: %q\nstatus: %q\npriority: \"p2\"\nrisk: \"low\"\nowned_paths:\n  - \"src\"\n%s%screated_at: %q\nupdated_at: %q\n---\n\n# %s\n\n## Intent\nDo it.\n",
		id, id, v7EpicFromTaskID(id), status, closed, extra, daysAgo(touchedDaysAgo+1), daysAgo(touchedDaysAgo), id)
	if err := writeText(filepath.Join(vault, "work", "tasks", id+".md"), content); err != nil {
		t.Fatal(err)
	}
}

func writeLifecycleWave(t *testing.T, vault, id, status string, landedDaysAgo int, members ...string) {
	t.Helper()
	list := ""
	for _, member := range members {
		list += fmt.Sprintf("  - %q\n", member)
	}
	landed := ""
	if status == "landed" {
		landed = fmt.Sprintf("landed_at: %q\n", daysAgo(landedDaysAgo))
	}
	content := fmt.Sprintf("---\nschema: \"tusker.wave/v7\"\nkind: \"wave\"\nid: %q\nproject: \"vault\"\ntitle: \"Wave %s\"\nstatus: %q\nmembers:\n%s%supdated_at: %q\n---\n\n# %s\n", id, id, status, list, landed, daysAgo(landedDaysAgo), id)
	if err := writeText(filepath.Join(vault, "work", "waves", id+".md"), content); err != nil {
		t.Fatal(err)
	}
}

// TestArchiveMovesClosedWorkAndKeepsItReachable: archive moves old closed
// tasks and an old landed wave with its members, holds a task whose wave is
// still open, and afterwards show finds archived records, dependencies on
// them are satisfied, and new IDs skip archived ones.
func TestArchiveMovesClosedWorkAndKeepsItReachable(t *testing.T) {
	vault := lifecycleFixtureVault(t)
	writeLifecycleTask(t, vault, "ARC-T-0001", "ready", 1, "dependencies:\n  - \"ARC-T-0002:hard\"\n")
	writeLifecycleTask(t, vault, "ARC-T-0002", "done", 45, "")
	writeLifecycleTask(t, vault, "ARC-T-0003", "cancelled", 40, "")
	writeLifecycleTask(t, vault, "ARC-T-0004", "done", 5, "")                    // too recent
	writeLifecycleTask(t, vault, "ARC-T-0005", "done", 50, "wave: \"W-0002\"\n") // held: open wave
	writeLifecycleTask(t, vault, "ARC-T-0006", "backlog", 3, "wave: \"W-0002\"\n")
	writeLifecycleTask(t, vault, "ARC-T-0007", "done", 60, "wave: \"W-0001\"\n")
	writeLifecycleTask(t, vault, "ARC-T-0009", "done", 70, "")
	writeLifecycleWave(t, vault, "W-0001", "landed", 59, "ARC-T-0007")
	writeLifecycleWave(t, vault, "W-0002", "open", 3, "ARC-T-0005", "ARC-T-0006")

	idx, err := loadV7Index(vault)
	if err != nil {
		t.Fatal(err)
	}
	plan := planArchive(vault, idx, time.Now().UTC(), defaultLifecycleConfig())
	var moved []string
	for _, move := range plan.Moves {
		moved = append(moved, move.ID)
	}
	if got, want := strings.Join(moved, ","), "ARC-T-0002,ARC-T-0003,ARC-T-0007,ARC-T-0009,W-0001"; got != want {
		t.Fatalf("archive plan = %s, want %s (held %+v)", got, want, plan.Held)
	}
	if len(plan.Held) != 1 || plan.Held[0].ID != "ARC-T-0005" {
		t.Fatalf("held = %+v, want ARC-T-0005 held by its open wave", plan.Held)
	}
	if _, err := applyArchive(plan); err != nil {
		t.Fatal(err)
	}
	month := time.Now().UTC().Add(-45 * 24 * time.Hour).Format("2006-01")
	if !fileExists(filepath.Join(vault, archiveDirName, month, "ARC-T-0002.md")) || fileExists(filepath.Join(vault, "work", "tasks", "ARC-T-0002.md")) {
		t.Fatalf("ARC-T-0002 was not moved to archive/%s/ under its own name", month)
	}

	// Every vault scan skips the archive.
	notes, err := listAllNotes(vault)
	if err != nil {
		t.Fatal(err)
	}
	for _, note := range notes {
		if strings.HasPrefix(note.RelativePath, archiveDirName+"/") {
			t.Fatalf("vault scan returned archived record %s", note.RelativePath)
		}
	}
	idx, err = loadV7Index(vault)
	if err != nil {
		t.Fatal(err)
	}
	if _, live := idx.Tasks["ARC-T-0002"]; live {
		t.Fatal("archived task is still in the live index")
	}

	// Dependencies on an archived done task stay satisfied.
	if edge, blocked := v7BlockingDependencyForReadiness(idx.Tasks["ARC-T-0001"], idx); blocked {
		t.Fatalf("dependency on archived done task blocks: %+v", edge)
	}
	if projected := v7ProjectedTaskState(vault, idx.Tasks["ARC-T-0001"], idx); stringField(projected, "readiness") != "ready" {
		t.Fatalf("readiness with archived dependency = %v", projected["readiness"])
	}
	if dep, ok := idx.dependencyTask("ARC-T-0002"); !ok || stringField(dep.Data, "status") != "done" {
		t.Fatalf("archived dependency not resolved: %v %v", ok, dep.Data)
	}

	// IDs are never reused: the next task is ARC-T-0010 (ARC-T-0009 is
	// archived), the next wave W-0003 (W-0001 is archived, W-0002 live).
	if seq := nextV7Sequence(vault, "ARC", "task"); seq != 10 {
		t.Fatalf("next ARC task sequence = %d, want 10", seq)
	}
	if id := nextSafeV7TaskID(vault, "ARC"); id != "ARC-T-0010" {
		t.Fatalf("next safe task ID = %s", id)
	}
	if id := nextV7WaveIDFromIndex(idx); id != "W-0003" {
		t.Fatalf("next wave ID = %s, want W-0003", id)
	}

	// show finds archived records and says so.
	out := captureStdout(t, func() {
		if _, err := showRun(Args{"vault": vault, "_pos0": "ARC-T-0009", "_pos": "ARC-T-0009"}); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.HasPrefix(out, "ARCHIVED ARC-T-0009") || !strings.Contains(out, "Task ARC-T-0009") {
		t.Fatalf("show of an archived task:\n%s", out)
	}
	out = captureStdout(t, func() {
		if _, err := showRun(Args{"vault": vault, "_pos0": "W-0001", "_pos": "W-0001"}); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.HasPrefix(out, "ARCHIVED W-0001") {
		t.Fatalf("show of an archived wave:\n%s", out)
	}
	out = captureStdout(t, func() {
		if err := listArchivedCmd(Args{"vault": vault}); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "ARC-T-0003") || !strings.Contains(out, "W-0001") || !strings.Contains(out, "5 archived") {
		t.Fatalf("list --archived:\n%s", out)
	}

	// A second run finds nothing new and never overwrites.
	idx, _ = loadV7Index(vault)
	if again := planArchive(vault, idx, time.Now().UTC(), defaultLifecycleConfig()); len(again.Moves) != 0 {
		t.Fatalf("second archive plan = %+v", again.Moves)
	}
}

// TestDormantTasksHideAndWakeOnTouch: an open backlog task untouched 14+
// days is dormant, hidden from the open list behind one footer, listed by
// --dormant, and active again after any write.
func TestDormantTasksHideAndWakeOnTouch(t *testing.T) {
	vault := lifecycleFixtureVault(t)
	writeLifecycleTask(t, vault, "DRM-T-0001", "backlog", 20, "")
	writeLifecycleTask(t, vault, "DRM-T-0002", "backlog", 2, "")
	writeLifecycleTask(t, vault, "DRM-T-0003", "ready", 40, "") // ready is never dormant
	now, cfg := time.Now().UTC(), defaultLifecycleConfig()
	note := walkthroughNote(t, vault, "DRM-T-0001")
	if got := taskLifecycle(note.Data, now, cfg); got != lifecycleDormant {
		t.Fatalf("lifecycle = %s, want dormant", got)
	}
	if got := taskLifecycle(walkthroughNote(t, vault, "DRM-T-0003").Data, now, cfg); got != lifecycleActive {
		t.Fatalf("an old ready task = %s, want active", got)
	}

	list := func(extra Args) string {
		args := Args{"vault": vault, "_pos0": "DRM", "_pos": "DRM"}
		for k, v := range extra {
			args[k] = v
		}
		return captureStdout(t, func() {
			if err := listNotesCmd(args); err != nil {
				t.Fatal(err)
			}
		})
	}
	out := list(nil)
	if strings.Contains(out, "DRM-T-0001") || !strings.Contains(out, "DRM-T-0002") || !strings.Contains(out, "1 dormant") || !strings.Contains(out, "--dormant") {
		t.Fatalf("default list must hide the dormant task behind one line:\n%s", out)
	}
	if out := list(Args{"dormant": "true"}); !strings.Contains(out, "DRM-T-0001") || strings.Contains(out, "DRM-T-0002") {
		t.Fatalf("--dormant must list only dormant tasks:\n%s", out)
	}
	if out := list(Args{"all": "true"}); !strings.Contains(out, "DRM-T-0001") {
		t.Fatalf("--all must show dormant tasks:\n%s", out)
	}

	// The Now screen hides it from the unit's work and counts it.
	in := nowInputFromNotes(mustListNotes(t, vault), now)
	view := buildNowView(in, "p")
	if view.DormantTasks != 1 {
		t.Fatalf("now dormant tasks = %d, want 1", view.DormantTasks)
	}

	// Any write wakes it: here a park (which sets updated_at).
	captureStdout(t, func() {
		if err := parkCmd(Args{"vault": vault, "_pos0": "DRM-T-0001", "reason": "waits for the sync rewrite", "by": "agent:test", "local": "true"}); err != nil {
			t.Fatal(err)
		}
	})
	woke := walkthroughNote(t, vault, "DRM-T-0001")
	if got := taskLifecycle(woke.Data, time.Now().UTC(), cfg); got != lifecycleActive {
		t.Fatalf("after a write lifecycle = %s, want active", got)
	}
	if stringField(woke.Data, "status") != "idea" || stringField(woke.Data, "park_reason") != "waits for the sync rewrite" || stringField(woke.Data, "parked_from") != "backlog" {
		t.Fatalf("park fields = %v", woke.Data)
	}
	if out := list(nil); !strings.Contains(out, "DRM-T-0001") {
		t.Fatalf("a touched task must show again:\n%s", out)
	}
}

func mustListNotes(t *testing.T, vault string) []Note {
	t.Helper()
	notes, err := listAllNotes(vault)
	if err != nil {
		t.Fatal(err)
	}
	return notes
}

// TestWaveLastTouchedComesFromMembers: a wave's last_touched is its newest
// member write; an open wave with no member touched in 14 days is dormant,
// and `tusker now` puts it in the dormant list with lastTouched set.
func TestWaveLastTouchedComesFromMembers(t *testing.T) {
	vault := lifecycleFixtureVault(t)
	writeLifecycleTask(t, vault, "WAV-T-0001", "backlog", 30, "wave: \"W-0001\"\n")
	writeLifecycleTask(t, vault, "WAV-T-0002", "backlog", 20, "wave: \"W-0001\"\n")
	writeLifecycleTask(t, vault, "WAV-T-0003", "backlog", 2, "wave: \"W-0002\"\n")
	writeLifecycleWave(t, vault, "W-0001", "open", 1, "WAV-T-0001", "WAV-T-0002")
	writeLifecycleWave(t, vault, "W-0002", "open", 90, "WAV-T-0003")
	idx, err := loadV7Index(vault)
	if err != nil {
		t.Fatal(err)
	}
	now, cfg := time.Now().UTC(), defaultLifecycleConfig()
	touched, ok := waveLastTouched(idx.Waves["W-0001"], idx.Tasks)
	want, _ := nowParseTime(daysAgo(20))
	if !ok || touched.Sub(want).Abs() > 2*time.Second {
		t.Fatalf("W-0001 last touched = %s, want its newest member write %s (not the wave's own updated_at)", touched, want)
	}
	if !waveDormant(idx.Waves["W-0001"], idx.Tasks, now, cfg) {
		t.Fatal("W-0001 (members untouched 20+ days) must be dormant")
	}
	if waveDormant(idx.Waves["W-0002"], idx.Tasks, now, cfg) {
		t.Fatal("W-0002 (a member touched 2 days ago) must not be dormant, whatever the wave's own age")
	}
	view := buildNowView(nowInputFromNotes(mustListNotes(t, vault), now), "p")
	found := false
	for _, unit := range view.Dormant {
		if unit.ID == "W-0001" {
			found = unit.LastTouched != ""
		}
		if unit.ID == "W-0002" {
			t.Fatal("W-0002 listed as dormant by now")
		}
	}
	if !found {
		t.Fatalf("now must list W-0001 as dormant with lastTouched: %+v", view.Dormant)
	}
	text := renderNowTextMode(view, now, false, false)
	if !strings.Contains(text, "dormant units") || !strings.Contains(text, "--dormant") {
		t.Fatalf("now text must end with one dormant line:\n%s", text)
	}
}

// TestStopCancelBatchDetachesAndParkReadsParked: `tusker stop A B --cancel
// --reason` cancels both, detaches the open dependent by default and lists
// the files it changed; a parked task reads readiness "parked" with its
// reason, and unpark restores the status it came from.
func TestStopCancelBatchDetachesAndParkReadsParked(t *testing.T) {
	vault := pickupV7TestVault(t)
	for _, title := range []string{"One", "Two"} {
		mustRunPickupTest(t, Args{"vault": vault, "quiet": "true", "epic": "APP", "title": title, "risk": "low", "priority": "p1", "owned-paths": "src", "v7": "true"}, newV7Task)
	}
	mustRunPickupTest(t, Args{"vault": vault, "quiet": "true", "epic": "APP", "title": "Dependent", "risk": "low", "priority": "p1", "dependencies": "APP-T-0001:hard", "owned-paths": "src", "v7": "true"}, newV7Task)
	mustRunPickupTest(t, Args{"vault": vault, "quiet": "true", "epic": "APP", "title": "Park me", "risk": "low", "priority": "p1", "owned-paths": "src", "v7": "true"}, newV7Task)

	out := captureStdout(t, func() {
		if err := stopCmd(Args{"vault": vault, "_pos0": "APP-T-0001", "_pos1": "APP-T-0002", "cancel": "true", "reason": "Obsolete: the feature was dropped", "by": "agent:test", "local": "true"}); err != nil {
			t.Fatal(err)
		}
	})
	for _, id := range []string{"APP-T-0001", "APP-T-0002"} {
		if status := stringField(mustTaskData(t, vault, id), "status"); status != "cancelled" {
			t.Fatalf("%s status = %s, want cancelled", id, status)
		}
	}
	if deps := normalizeList(mustTaskData(t, vault, "APP-T-0003")["dependencies"]); len(deps) != 0 {
		t.Fatalf("dependent still lists %v", deps)
	}
	if !strings.Contains(out, "detached") || !strings.Contains(out, "APP-T-0003") || !strings.Contains(out, "Changed ") || !strings.Contains(out, "work/tasks/APP-T-0003.md") {
		t.Fatalf("stop output must name the detached dependent and every changed file:\n%s", out)
	}

	captureStdout(t, func() {
		if err := parkCmd(Args{"vault": vault, "_pos0": "APP-T-0004", "reason": "waits for the sync rewrite", "by": "agent:test", "local": "true"}); err != nil {
			t.Fatal(err)
		}
	})
	parked := mustTaskData(t, vault, "APP-T-0004")
	if stringField(parked, "status") != "idea" || stringField(parked, "readiness") != "parked" || stringField(parked, "parked_by") != "agent:test" {
		t.Fatalf("parked task = status %v readiness %v by %v", parked["status"], parked["readiness"], parked["parked_by"])
	}
	if err := parkCmd(Args{"vault": vault, "_pos0": "APP-T-0004", "by": "agent:test", "local": "true"}); err == nil {
		t.Fatal("park without --reason must fail")
	}
	captureStdout(t, func() {
		if err := unparkCmd(Args{"vault": vault, "_pos0": "APP-T-0004", "by": "agent:test", "local": "true"}); err != nil {
			t.Fatal(err)
		}
	})
	unparked := mustTaskData(t, vault, "APP-T-0004")
	if stringField(unparked, "status") != stringField(parked, "parked_from") || stringField(unparked, "park_reason") != "" {
		t.Fatalf("unpark = status %v (parked from %v), park_reason %q", unparked["status"], parked["parked_from"], stringField(unparked, "park_reason"))
	}
}
