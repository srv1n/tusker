package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var inflightNow = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

func inflightKnown(ids ...string) map[string]bool {
	known := map[string]bool{}
	for _, id := range ids {
		known[id] = true
	}
	return known
}

func TestTaskIDForBranchMapsEpicAndDigits(t *testing.T) {
	known := inflightKnown("DPR-T-0014", "DPR-T-0003", "ALR-T-0043")
	for branch, want := range map[string]string{
		"dpr-0014":           "DPR-T-0014",
		"dpr-0014c":          "DPR-T-0014",
		"dpr-t-0014":         "DPR-T-0014",
		"agent/dpr-0014-fix": "DPR-T-0014",
		"DPR-0014b":          "DPR-T-0014",
		"dpr-3":              "DPR-T-0003",
		"dpr-ops":            "",
		"dpr-desktop":        "",
		"main":               "",
		"xyz-0014":           "",
		"dpr-0099":           "",
	} {
		if got := taskIDForBranch(branch, known); got != want {
			t.Errorf("taskIDForBranch(%q) = %q, want %q", branch, got, want)
		}
	}
}

func TestTaskIDsInCommitSubjects(t *testing.T) {
	known := inflightKnown("DPR-T-0013", "DPR-T-0036", "ALR-T-0043")
	if got := taskIDsInText("DPR-T-0036 (A1-A3): see dpr-t-0013 and ZZZ-T-0001", known); strings.Join(got, ",") != "DPR-T-0036,DPR-T-0013" {
		t.Fatalf("mentions = %v", got)
	}
	if got := taskIDsLeading("DPR-T-0013: build log, follows ALR-T-0043", known); strings.Join(got, ",") != "DPR-T-0013" {
		t.Fatalf("leading = %v", got)
	}
	if got := taskIDsLeading("DPR rulings: DPR-T-0013 waits", known); len(got) != 0 {
		t.Fatalf("a mention after the colon does not lead: %v", got)
	}
}

func inflightTasks() []Note {
	task := func(id, status string, extra map[string]any) Note {
		data := map[string]any{"id": id, "kind": "task", "title": "Task " + id, "status": status, "epic": "DPR", "updated_at": "2026-11-01T00:00:00Z", "updated_by": "agent:a"}
		for k, v := range extra {
			data[k] = v
		}
		return Note{RelativePath: "work/tasks/" + id + ".md", Data: data}
	}
	return []Note{
		task("DPR-T-0012", "backlog", nil),
		task("DPR-T-0013", "backlog", nil),
		task("DPR-T-0014", "backlog", nil),
		task("DPR-T-0020", "done", map[string]any{"closed_at": "2026-12-09T08:00:00Z"}),
		task("DPR-T-0021", "review", nil),
		task("DPR-T-0022", "backlog", nil),
		task("DPR-T-0023", "ready", nil),
		task("DPR-T-0024", "backlog", map[string]any{"updated_at": "2026-12-09T11:00:00Z", "updated_by": "agent:tidy"}),
		task("DPR-T-0025", "backlog", map[string]any{"updated_at": "2026-12-09T11:00:00Z", "updated_by": "human:sarav"}),
		task("DPR-T-0026", "done", map[string]any{"closed_at": "2026-12-01T08:00:00Z"}),
	}
}

func TestInFlightFromCommitsByBranchAndSubject(t *testing.T) {
	act := repoActivity{
		DefaultBranch: "main", DefaultTip: "m2",
		BranchTips: map[string]time.Time{"dpr-0014c": inflightNow.Add(-24 * time.Minute), "dpr-0099": inflightNow},
		Commits: []gitCommit{
			{Hash: "m2", At: inflightNow.Add(-10 * time.Minute), Parents: []string{"m1"}, Source: "main", Subject: "Docs only"},
			{Hash: "b1", At: inflightNow.Add(-24 * time.Minute), Parents: []string{"m1"}, Source: "dpr-0014c", Subject: "Fix the runbook"},
			{Hash: "m1", At: inflightNow.Add(-2 * time.Hour), Parents: []string{"m0"}, Source: "dpr-0014c", Subject: "DPR-T-0013: rebuild cards"},
			{Hash: "x1", At: inflightNow.Add(-3 * time.Hour), Source: "dpr-x", Subject: "DPR-T-0020: after close; DPR-T-0021 too"},
			{Hash: "old", At: inflightNow.Add(-20 * time.Hour), Source: "main", Subject: "DPR-T-0022: too old for the window"},
		},
	}
	ev := collectActivityEvidence(inflightTasks(), act, inflightNow, defaultLifecycleConfig())
	if got := ev.byTask["DPR-T-0014"]; len(got) == 0 || got[0].Source != "commit" || got[0].Detail != "dpr-0014c" {
		t.Fatalf("branch dpr-0014c must put DPR-T-0014 in flight: %+v", got)
	}
	// m1 is on main: the label names main, not the branch --source happened to report.
	if got := ev.byTask["DPR-T-0013"]; len(got) == 0 || got[0].Detail != "main" {
		t.Fatalf("subject DPR-T-0013 must put it in flight on main: %+v", got)
	}
	for _, id := range []string{"DPR-T-0020", "DPR-T-0021", "DPR-T-0022"} {
		if got := ev.byTask[id]; len(got) > 0 {
			t.Fatalf("%s must not be in flight (closed, in review, or outside the window): %+v", id, got)
		}
	}
	if got := nowEvidenceText("commit", "dpr-0014c", "", inflightNow.Add(-24*time.Minute).Format(time.RFC3339), inflightNow); got != "commit 24m ago on dpr-0014c" {
		t.Fatalf("reason = %q", got)
	}
}

func TestInFlightFromWorktreeNeedsUnmergedRecentBranch(t *testing.T) {
	act := repoActivity{
		DefaultBranch: "main",
		Worktrees: []gitWorktree{
			{Path: "/w/backend-dpr-0012", Branch: "dpr-0012", TouchedAt: inflightNow.Add(-time.Hour)},
			{Path: "/w/backend-dpr-0013", Branch: "dpr-0013", TouchedAt: inflightNow.Add(-time.Hour)},
			{Path: "/w/backend-dpr-0014", Branch: "dpr-0014", TouchedAt: inflightNow.Add(-5 * 24 * time.Hour)},
		},
		Unmerged: map[string]bool{"dpr-0012": true, "dpr-0014": true},
	}
	ev := collectActivityEvidence(inflightTasks(), act, inflightNow, defaultLifecycleConfig())
	if got := ev.byTask["DPR-T-0012"]; len(got) != 1 || got[0].Source != "worktree" || got[0].Detail != "backend-dpr-0012" {
		t.Fatalf("unmerged worktree must count: %+v", got)
	}
	if got := ev.byTask["DPR-T-0013"]; len(got) != 0 {
		t.Fatalf("a merged worktree branch is not in flight: %+v", got)
	}
	if got := ev.byTask["DPR-T-0014"]; len(got) != 0 {
		t.Fatalf("a worktree untouched for days is not in flight: %+v", got)
	}
}

func TestInFlightFromDirtyTaskFileAndEdits(t *testing.T) {
	act := repoActivity{Dirty: map[string]time.Time{
		"work/tasks/DPR-T-0022.md": inflightNow.Add(-40 * time.Minute),
		"work/tasks/DPR-T-0023.md": inflightNow.Add(-3 * 24 * time.Hour),
		"work/tasks/DPR-T-0026.md": inflightNow.Add(-time.Minute),
	}}
	cfg := defaultLifecycleConfig()
	ev := collectActivityEvidence(inflightTasks(), act, inflightNow, cfg)
	if got := ev.byTask["DPR-T-0022"]; len(got) != 1 || got[0].Source != "edit" || got[0].Detail != "uncommitted" {
		t.Fatalf("an uncommitted task file edited 40m ago is in flight: %+v", got)
	}
	if got := nowEvidenceText("edit", "uncommitted", "", inflightNow.Add(-40*time.Minute).Format(time.RFC3339), inflightNow); got != "task file edited 40m ago, uncommitted" {
		t.Fatalf("reason = %q", got)
	}
	if got := ev.byTask["DPR-T-0023"]; len(got) != 0 {
		t.Fatalf("an old uncommitted edit is not in flight: %+v", got)
	}
	if got := ev.byTask["DPR-T-0026"]; len(got) != 0 {
		t.Fatalf("a closed task is never in flight: %+v", got)
	}
	if got := ev.byTask["DPR-T-0025"]; len(got) != 1 || got[0].Actor != "human:sarav" {
		t.Fatalf("a recent edit by a person counts: %+v", got)
	}
	if got := ev.byTask["DPR-T-0024"]; len(got) != 0 {
		t.Fatalf("a tidy write is housekeeping, not work: %+v", got)
	}
	cfg.ActiveHours = 1
	if got := collectActivityEvidence(inflightTasks(), act, inflightNow, cfg).byTask["DPR-T-0025"]; len(got) != 1 {
		t.Fatalf("an edit 1h ago is inside a 1h window: %+v", got)
	}
	cfg.ActiveHours = 0
	if cfg.activeWindow() != 12*time.Hour {
		t.Fatalf("default window = %s", cfg.activeWindow())
	}
}

func TestLandedTodayFromClosesAndMerges(t *testing.T) {
	act := repoActivity{
		DefaultBranch: "main", DefaultTip: "m3",
		Commits: []gitCommit{
			{Hash: "m3", At: inflightNow.Add(-time.Hour), Parents: []string{"m2", "b1"}, Source: "main", Subject: "Merge branch 'dpr-0014b'"},
			{Hash: "b1", At: inflightNow.Add(-90 * time.Minute), Parents: []string{"m2"}, Source: "dpr-0014b", Subject: "DPR-T-0013: side commit"},
			{Hash: "m2", At: inflightNow.Add(-3 * time.Hour), Parents: []string{"m1"}, Source: "main", Subject: "DPR-T-0022: direct on main"},
			{Hash: "m1", At: inflightNow.Add(-4 * time.Hour), Parents: []string{"m0"}, Source: "main", Subject: "Rulings: DPR-T-0023 waits; DPR-T-0026 noted"},
		},
	}
	ev := collectActivityEvidence(inflightTasks(), act, inflightNow, defaultLifecycleConfig())
	got := map[string]nowLanded{}
	for _, row := range ev.landed {
		got[row.ID] = row
	}
	if row := got["DPR-T-0020"]; row.How != "closed" {
		t.Fatalf("closed in the last day = %+v", ev.landed)
	}
	if row := got["DPR-T-0014"]; row.How != "merged" || row.Detail != "dpr-0014b" || !row.Open {
		t.Fatalf("merge of dpr-0014b lands DPR-T-0014: %+v", row)
	}
	if row := got["DPR-T-0013"]; row.How != "merged" {
		t.Fatalf("a merged commit leading with DPR-T-0013 lands it: %+v", row)
	}
	if row := got["DPR-T-0022"]; row.How != "commit" {
		t.Fatalf("a main commit leading with the ID lands it: %+v", row)
	}
	for _, id := range []string{"DPR-T-0023", "DPR-T-0026"} {
		if _, ok := got[id]; ok {
			t.Fatalf("%s is only mentioned (or closed long ago): %+v", id, got[id])
		}
	}
	if ev.landed[0].How != "merged" || ev.landed[len(ev.landed)-1].ID != "DPR-T-0020" {
		t.Fatalf("newest first: %+v", ev.landed)
	}
}

func TestNowTextShowsInFlightLandedAndNeeds(t *testing.T) {
	in := nowTestInput()
	in.Tasks = append(in.Tasks, nowTestTask("EPC-T-0008", "backlog", nil))
	in.Activity = repoActivity{DefaultBranch: "main", Commits: []gitCommit{
		{Hash: "a", At: in.Now.Add(-24 * time.Minute), Source: "epc-0008", Subject: "EPC-T-0008: start"},
	}}
	in.Escalations = []Note{{Data: map[string]any{"id": "ESC-0001", "status": "open", "severity": "P1", "task": "EPC-T-0004", "description": "lease stuck"}}}
	view := buildNowView(in, "p")
	if len(view.InFlight) != 2 || view.InFlight[0].ID != "EPC-T-0008" || view.InFlight[0].Reason != "commit 24m ago on epc-0008" {
		t.Fatalf("in flight = %+v", view.InFlight)
	}
	text := renderNowText(view, in.Now, false)
	for _, want := range []string{
		"Now · p · 2 in flight · 1 landed today · 2 need you",
		"in flight: EPC-T-0008 (commit 24m ago on epc-0008), EPC-T-0002 (claimed by agent:b 30m ago)",
		"landed today: EPC-T-0001 (closed 3h ago)",
		"review     EPC-T-0005",
		"escalation EPC-T-0004  Look into it, then resolve or dismiss it: lease stuck",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
}

func TestNowNeedsSayWhatEachNeeds(t *testing.T) {
	in := nowTestInput()
	in.ServeNeeds = []serveNeedItem{
		{"id": "need-gate-EPC-G-0001", "kind": "provision", "taskId": "EPC-T-0004", "taskTitle": "T4", "gateId": "EPC-G-0001",
			"humanAction": &serveHumanAction{RawKind: "auth", Action: "Sign in to the proxy account"}},
		{"id": "need-gate-EPC-G-0002", "kind": "clarify", "taskId": "EPC-T-0001", "taskTitle": "T1", "gateId": "EPC-G-0002"},
		{"id": "need-question-m1", "kind": "question", "taskId": "EPC-T-0003", "taskTitle": "T3", "body": "Which bucket?"},
	}
	needs := buildNowNeeds(in)
	want := []string{
		"gate:Give access: Sign in to the proxy account",
		"gate:Task is done but gate EPC-G-0002 is still open: satisfy or waive it",
		"question:Answer the agent: Which bucket?",
		"review:Check the proof, then accept it or send it back",
	}
	if len(needs) != len(want) {
		t.Fatalf("needs = %+v", needs)
	}
	for i, need := range needs {
		if got := need.Kind + ":" + need.Need; got != want[i] {
			t.Errorf("need %d = %q, want %q", i, got, want[i])
		}
	}
}

func TestParseGitActivityOutputs(t *testing.T) {
	commits := parseActivityLog("h1\t1796791435\tp1 p2\trefs/heads/main\tMerge branch 'dpr-0014b'\nh2\t1796790359\tp3\trefs/heads/dpr-0014b\tDPR-T-0014: tab\tin subject\n")
	if len(commits) != 2 || commits[0].Source != "main" || len(commits[0].Parents) != 2 || commits[1].Subject != "DPR-T-0014: tab\tin subject" {
		t.Fatalf("commits = %+v", commits)
	}
	tips, heads := parseBranchTips("main\t1796791435\tabc\ndpr-0014c\t1796791272\tdef\n")
	if heads["main"] != "abc" || tips["dpr-0014c"].Unix() != 1796791272 {
		t.Fatalf("tips = %v heads = %v", tips, heads)
	}
	worktrees := parseWorktrees("worktree /r/backend\nHEAD 1\nbranch refs/heads/main\n\nworktree /r/backend-deploy\nHEAD 1\ndetached\n\nworktree /r/backend-dpr-0014c\nHEAD 2\nbranch refs/heads/dpr-0014c\n", "/r/backend", tips)
	if len(worktrees) != 1 || worktrees[0].Branch != "dpr-0014c" || !worktrees[0].TouchedAt.Equal(tips["dpr-0014c"]) {
		t.Fatalf("worktrees = %+v", worktrees)
	}
	paths := parsePorcelainPaths(" M .tusker/work/tasks/A.md\x00?? .tusker/work/tasks/B.md\x00R  new.md\x00old.md\x00")
	if strings.Join(paths, ",") != ".tusker/work/tasks/A.md,.tusker/work/tasks/B.md,new.md" {
		t.Fatalf("paths = %v", paths)
	}
}

// The real git read: a commit on a task branch, a worktree and a dirty task
// file, all found by readRepoActivity without writing to the repo.
func TestReadRepoActivityFindsBranchWorktreeAndDirtyFile(t *testing.T) {
	slowTest(t)
	repo := t.TempDir()
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	vault := filepath.Join(repo, ".tusker")
	taskPath := filepath.Join(vault, "work", "tasks", "DPR-T-0014.md")
	if err := os.MkdirAll(filepath.Dir(taskPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(taskPath, []byte("---\nid: DPR-T-0014\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(repo, "init", "-q", "-b", "main")
	git(repo, "add", ".")
	git(repo, "commit", "-q", "-m", "seed")
	git(repo, "branch", "dpr-0014c")
	worktree := filepath.Join(t.TempDir(), "backend-dpr-0014c")
	git(repo, "worktree", "add", "-q", worktree, "dpr-0014c")
	git(worktree, "commit", "-q", "--allow-empty", "-m", "DPR-T-0014: first step")
	if err := os.WriteFile(taskPath, []byte("---\nid: DPR-T-0014\nstatus: backlog\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	act := readRepoActivity(vault, time.Now().Add(-time.Hour))
	if act.DefaultBranch != "main" || act.DefaultTip == "" {
		t.Fatalf("default = %q %q", act.DefaultBranch, act.DefaultTip)
	}
	if len(act.Worktrees) != 1 || act.Worktrees[0].Branch != "dpr-0014c" || !act.Unmerged["dpr-0014c"] {
		t.Fatalf("worktrees = %+v unmerged = %v", act.Worktrees, act.Unmerged)
	}
	if _, ok := act.Dirty["work/tasks/DPR-T-0014.md"]; !ok {
		t.Fatalf("dirty = %v", act.Dirty)
	}
	found := false
	for _, commit := range act.Commits {
		found = found || commit.Subject == "DPR-T-0014: first step" && commit.Source == "dpr-0014c"
	}
	if !found {
		t.Fatalf("commits = %+v", act.Commits)
	}
	task := Note{RelativePath: "work/tasks/DPR-T-0014.md", Data: map[string]any{"id": "DPR-T-0014", "status": "backlog"}}
	ev := collectActivityEvidence([]Note{task}, act, time.Now(), defaultLifecycleConfig())
	sources := map[string]bool{}
	for _, item := range ev.byTask["DPR-T-0014"] {
		sources[item.Source] = true
	}
	if !sources["commit"] || !sources["worktree"] || !sources["edit"] {
		t.Fatalf("evidence = %+v", ev.byTask["DPR-T-0014"])
	}
}

func TestNowNeedsDormantReviewsAndEscalationsLeaveTheCount(t *testing.T) {
	in := nowTestInput() // now = 2026-12-08T12:00Z; EPC-T-0005 is in review, touched 2h ago
	in.Tasks = append(in.Tasks, nowTestTask("EPC-T-0009", "review", map[string]any{"updated_at": "2026-11-01T00:00:00Z"}))
	in.Escalations = []Note{
		{Data: map[string]any{"id": "ESC-0001", "status": "open", "severity": "P1", "task": "EPC-T-0004", "last_seen_at": "2026-09-22T11:08:24Z", "updated_at": "2026-12-08T06:00:00Z"}},
		{Data: map[string]any{"id": "ESC-0002", "status": "open", "severity": "P1", "task": "EPC-T-0003", "last_seen_at": "2026-12-07T11:08:24Z"}},
	}
	in.ServeNeeds = []serveNeedItem{
		{"id": "need-gate-G1", "kind": "provision", "taskId": "EPC-T-0004", "gateId": "G1"},
		{"id": "need-gate-G2", "kind": "provision", "taskId": "EPC-T-0004", "gateId": "G2"},
		{"id": "need-gate-G3", "kind": "clarify", "taskId": "EPC-T-0004", "gateId": "G3"},
	}
	needs := buildNowNeeds(in)
	dormant := map[string]bool{}
	for _, need := range needs {
		dormant[need.ID] = need.Dormant
	}
	if !dormant["need-review-EPC-T-0009"] || dormant["need-review-EPC-T-0005"] {
		t.Fatalf("a review untouched 14+ days is dormant, a fresh one is not: %+v", needs)
	}
	if !dormant["need-escalation-ESC-0001"] || dormant["need-escalation-ESC-0002"] {
		t.Fatalf("an escalation not seen for 14+ days is dormant even if the digest touched it: %+v", needs)
	}
	// Three gates on one task are one item: action EPC-T-0004, review EPC-T-0005, escalation ESC-0002.
	if got := nowNeedsLiveCount(needs); got != 3 {
		t.Fatalf("live count = %d, want 3: %+v", got, needs)
	}
	if got := buildNowView(in, "p").NeedsYouLive; got != 3 {
		t.Fatalf("view badge = %d", got)
	}
}
