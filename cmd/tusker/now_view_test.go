package main

import (
	"strings"
	"testing"
	"time"
)

func nowTestTask(id, status string, extra map[string]any) Note {
	data := map[string]any{"id": id, "kind": "task", "title": "Task " + id, "status": status, "epic": "EPC", "priority": "p1", "updated_at": "2026-12-08T10:00:00Z"}
	for k, v := range extra {
		data[k] = v
	}
	return Note{Data: data}
}

func nowTestInput() nowInput {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	return nowInput{
		Now:   now,
		Epics: []Note{{Data: map[string]any{"id": "EPC", "kind": "epic", "title": "Epic", "status": "ready"}}},
		Tasks: []Note{
			nowTestTask("EPC-T-0001", "done", map[string]any{"closed_at": "2026-12-08T09:00:00Z", "closed_by": "agent:a"}),
			nowTestTask("EPC-T-0002", "ready", map[string]any{"owner": "agent:b", "started_at": "2026-12-08T11:30:00Z", "dependencies": []any{"EPC-T-0001:hard"}}),
			nowTestTask("EPC-T-0003", "backlog", map[string]any{"dependencies": []any{"EPC-T-0002:hard"}}),
			nowTestTask("EPC-T-0004", "ready", map[string]any{"dependencies": []any{"EPC-T-0001:hard", "EPC-T-0003:hard"}}),
			nowTestTask("EPC-T-0005", "review", nil),
			nowTestTask("EPC-T-0006", "cancelled", nil),
			nowTestTask("EPC-T-0007", "ready", map[string]any{"owner": "agent:old", "started_at": "2026-11-01T00:00:00Z"}),
		},
	}
}

func TestNowRunningIsAFreshClaimWithoutDone(t *testing.T) {
	view := buildNowView(nowTestInput(), "p")
	if len(view.Units) != 1 {
		t.Fatalf("want one active unit, got %d", len(view.Units))
	}
	unit := view.Units[0]
	if unit.Running != 1 || unit.RunningTasks[0].ID != "EPC-T-0002" || unit.RunningTasks[0].Actor != "agent:b" || unit.RunningTasks[0].Source != "claim" {
		t.Fatalf("running = %+v", unit.RunningTasks)
	}
	if len(unit.StaleClaims) != 1 || unit.StaleClaims[0].ID != "EPC-T-0007" {
		t.Fatalf("a claim older than a day must be stale, not running: %+v", unit.StaleClaims)
	}
	if unit.Done != 1 || unit.Review != 1 || unit.Total != 6 || unit.Cancelled != 1 {
		t.Fatalf("counts = done %d review %d total %d cancelled %d", unit.Done, unit.Review, unit.Total, unit.Cancelled)
	}
	if unit.LastDone == nil || unit.LastDone.ID != "EPC-T-0001" {
		t.Fatalf("last done = %+v", unit.LastDone)
	}
}

func TestNowUnitOrdersByDependencyAndNamesWhatBlocksWait(t *testing.T) {
	detail, ok := buildNowUnit(nowTestInput(), "epc")
	if !ok {
		t.Fatal("unit not found")
	}
	var order []string
	byID := map[string]nowTask{}
	for _, task := range detail.Tasks {
		order = append(order, task.ID)
		byID[task.ID] = task
	}
	pos := func(id string) int {
		for i, v := range order {
			if v == id {
				return i
			}
		}
		return -1
	}
	if !(pos("EPC-T-0001") < pos("EPC-T-0002") && pos("EPC-T-0002") < pos("EPC-T-0003") && pos("EPC-T-0003") < pos("EPC-T-0004")) {
		t.Fatalf("not in dependency order: %v", order)
	}
	if got := byID["EPC-T-0004"]; got.State != "blocked" || strings.Join(got.WaitsOn, ",") != "EPC-T-0003" {
		t.Fatalf("EPC-T-0004 = %+v", got)
	}
	if got := byID["EPC-T-0003"]; got.State != "blocked" || strings.Join(got.WaitsOn, ",") != "EPC-T-0002" {
		t.Fatalf("EPC-T-0003 = %+v", got)
	}
	if byID["EPC-T-0004"].Layer != 2 || byID["EPC-T-0002"].Layer != 0 || byID["EPC-T-0001"].Layer != -1 {
		t.Fatalf("graph columns: %d %d %d", byID["EPC-T-0004"].Layer, byID["EPC-T-0002"].Layer, byID["EPC-T-0001"].Layer)
	}
	if strings.Join(byID["EPC-T-0004"].DependsOn, ",") != "EPC-T-0003" {
		t.Fatalf("graph edges must skip done dependencies: %v", byID["EPC-T-0004"].DependsOn)
	}
}

func TestNowIdleReadyUnitsAreInactive(t *testing.T) {
	in := nowTestInput()
	in.Now = in.Now.Add(30 * 24 * time.Hour)
	for _, task := range in.Tasks {
		delete(task.Data, "owner")
	}
	view := buildNowView(in, "p")
	if len(view.Units) != 0 || len(view.Inactive) != 1 {
		t.Fatalf("an untouched unit must go inactive: active %d inactive %d", len(view.Units), len(view.Inactive))
	}
}

func TestHiddenClosedFooter(t *testing.T) {
	if got := hiddenClosedFooter(map[string]int{"done": 12, "cancelled": 2}); got != "12 done, 2 cancelled hidden, --all to show" {
		t.Fatalf("footer = %q", got)
	}
	if hiddenClosedFooter(nil) != "" {
		t.Fatal("no hidden tasks, no footer")
	}
}

func TestWaveListCountsCancelledAndReviewBesideDone(t *testing.T) {
	tasks := []Note{
		{Data: map[string]any{"kind": "task", "id": "A-T-1", "status": "cancelled"}},
		{Data: map[string]any{"kind": "task", "id": "A-T-2", "status": "cancelled"}},
		{Data: map[string]any{"kind": "task", "id": "A-T-3", "status": "review"}},
		{Data: map[string]any{"kind": "task", "id": "A-T-4", "status": "done"}},
	}
	wave := Note{Data: map[string]any{"kind": "wave", "id": "W-1", "status": "landed", "members": []string{"A-T-1", "A-T-2", "A-T-3", "A-T-4"}}}
	notes := map[string]Note{"W-1": wave}
	for _, task := range tasks {
		notes[stringField(task.Data, "id")] = task
	}
	list := serveWaveList(serveSnapshot{waves: []Note{wave}, tasks: tasks, notesByID: notes})
	if got := list[0]; got.MemberCount != 4 || got.DoneCount != 1 || got.ReviewCount != 1 || got.CancelledCount != 2 {
		t.Fatalf("counts = %+v", got)
	}
}
