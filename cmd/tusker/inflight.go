package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// In flight: which open tasks someone is working on now, inferred from
// evidence that already exists. Agents rarely run `tusker start`, so Tusker
// must not depend on them reporting. A task that is not closed and not in
// review is in flight when any of these hold (strongest first):
//
//  1. a live run lease, status in_progress, or a `tusker start` claim younger
//     than a day (see nowRunning);
//  2. a commit within lifecycle.active_hours (default 12) on a local branch
//     whose subject names the task, or on a branch named for it
//     (dpr-0014c -> DPR-T-0014);
//  3. a linked worktree on a branch named for the task with commits not on the
//     default branch, touched within the window;
//  4. the task file uncommitted and edited within the window, or its
//     updated_at within the window by someone other than a maintenance actor
//     (tidy, archive, digest, the daemon).
//
// "Landed today" is tasks closed in the last 24 hours plus default-branch
// merges in the last 24 hours that name a task (in the merge subject, the
// merged branch's name, or a merged commit subject that leads with the ID) and
// default-branch commits that lead with a task ID.
//
// The repository is read with at most five read-only git calls (no call per
// task) and the result is cached for a few seconds per repo, so the web UI's
// refetches do not rerun git.

const (
	defaultActiveHours = 12
	landedWindow       = 24 * time.Hour
	repoActivityTTL    = 10 * time.Second
	gitActivityTimeout = 3 * time.Second
)

type gitCommit struct {
	Hash    string
	At      time.Time
	Parents []string
	Source  string // local branch the history walk reached it from
	Subject string
}

type gitWorktree struct {
	Path      string
	Branch    string
	TouchedAt time.Time // newest of the branch tip and the worktree's index
}

// repoActivity is the raw git and working-tree evidence for one repository.
type repoActivity struct {
	DefaultBranch string
	DefaultTip    string               // commit the default branch points at
	BranchTips    map[string]time.Time // local branch -> tip commit time
	Commits       []gitCommit          // local branches, newest first, within the read window
	Worktrees     []gitWorktree        // linked worktrees on a branch (the main checkout excluded)
	Unmerged      map[string]bool      // worktree branches with commits not on DefaultBranch
	Dirty         map[string]time.Time // vault-relative slash path of an uncommitted file -> mtime
}

// taskEvidence is one reason a task counts as in flight.
type taskEvidence struct {
	Source string // run status claim commit worktree edit
	Detail string // branch, worktree name, actor
	Actor  string
	At     time.Time
}

type nowLanded struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Epic   string `json:"epic,omitempty"`
	How    string `json:"how"`              // closed | merged | commit
	Detail string `json:"detail,omitempty"` // closer, branch
	At     string `json:"at"`
	Open   bool   `json:"open,omitempty"` // part of the work landed; the task is still open
	Reason string `json:"reason"`
}

var (
	taskIDInTextPattern = regexp.MustCompile(`(?i)\b([a-z][a-z0-9]*-t-[0-9]+)\b`)
	branchTaskPattern   = regexp.MustCompile(`^([a-z][a-z0-9]*)-(?:t-)?([0-9]{1,6})(?:[a-z0-9]{0,3}|[-_.].*)$`)
	mergeBranchPattern  = regexp.MustCompile(`^Merge (?:remote-tracking )?branch '([^']+)'`)
)

// taskIDsInText returns the known task IDs a commit subject names, in order.
func taskIDsInText(text string, known map[string]bool) []string {
	var out []string
	seen := map[string]bool{}
	for _, match := range taskIDInTextPattern.FindAllStringSubmatch(text, -1) {
		id := strings.ToUpper(match[1])
		if known[id] && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// taskIDsLeading returns the task IDs a subject leads with ("DPR-T-0013: …",
// "DPR-T-0036 (A4): …"): the part before the first colon.
func taskIDsLeading(subject string, known map[string]bool) []string {
	head, _, found := strings.Cut(subject, ":")
	if !found {
		return nil
	}
	return taskIDsInText(head, known)
}

// taskIDForBranch maps a branch named for a task to it: dpr-0014c, dpr-t-0014,
// agent/dpr-0014-fix -> DPR-T-0014. Only a known task ID counts.
func taskIDForBranch(branch string, known map[string]bool) string {
	name := strings.ToLower(strings.TrimSpace(branch))
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	match := branchTaskPattern.FindStringSubmatch(name)
	if match == nil {
		return ""
	}
	epic, digits := strings.ToUpper(match[1]), match[2]
	candidates := []string{epic + "-T-" + digits}
	if n, err := strconv.Atoi(digits); err == nil {
		candidates = append(candidates, fmt.Sprintf("%s-T-%04d", epic, n), fmt.Sprintf("%s-T-%d", epic, n))
	}
	for _, id := range candidates {
		if known[id] {
			return id
		}
	}
	return ""
}

// maintenanceActor is an actor whose writes are housekeeping, not work.
func maintenanceActor(actor string) bool {
	actor = strings.ToLower(strings.TrimSpace(actor))
	if actor == "" {
		return true
	}
	for _, word := range []string{"tidy", "archive", "digest", "daemon", "janitor", "sweep"} {
		if strings.Contains(actor, word) {
			return true
		}
	}
	return false
}

// ---- reading git ----------------------------------------------------------

var repoActivityCache sync.Map // key -> cachedRepoActivity

type cachedRepoActivity struct {
	activity repoActivity
	at       time.Time
}

// loadRepoActivity reads the repo's activity since `since`, reusing a read
// younger than repoActivityTTL that covers the same window.
func loadRepoActivity(vault string, since time.Time) repoActivity {
	if strings.TrimSpace(vault) == "" {
		return repoActivity{}
	}
	key := filepath.Clean(vault) + "|" + since.Truncate(time.Hour).Format(time.RFC3339)
	if cached, ok := repoActivityCache.Load(key); ok && time.Since(cached.(cachedRepoActivity).at) < repoActivityTTL {
		return cached.(cachedRepoActivity).activity
	}
	activity := readRepoActivity(vault, since)
	repoActivityCache.Store(key, cachedRepoActivity{activity: activity, at: time.Now()})
	return activity
}

func activityGit(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitActivityTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-optional-locks", "-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return out.String(), err
}

// readRepoActivity runs the read-only git calls for the vault's repository.
// Any failure leaves that part empty: missing evidence never fails a view.
func readRepoActivity(vault string, since time.Time) repoActivity {
	act := repoActivity{BranchTips: map[string]time.Time{}, Unmerged: map[string]bool{}, Dirty: map[string]time.Time{}}
	top, err := activityGit(vault, "rev-parse", "--show-toplevel")
	if err != nil {
		return act
	}
	repo := strings.TrimSpace(top)
	act.DefaultBranch = v7DefaultBranch(vault)
	var wg sync.WaitGroup
	var tips, log, worktrees, status string
	wg.Add(4)
	go func() {
		defer wg.Done()
		tips, _ = activityGit(repo, "for-each-ref", "--format=%(refname:short)%09%(committerdate:unix)%09%(objectname)", "refs/heads")
	}()
	go func() {
		defer wg.Done()
		log, _ = activityGit(repo, "log", "--branches", "--source", "--since=@"+strconv.FormatInt(since.Unix(), 10), "--format=%H%x09%ct%x09%P%x09%S%x09%s")
	}()
	go func() {
		defer wg.Done()
		worktrees, _ = activityGit(repo, "worktree", "list", "--porcelain")
	}()
	go func() {
		defer wg.Done()
		status, _ = activityGit(vault, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--", ".")
	}()
	wg.Wait()
	var heads map[string]string
	act.BranchTips, heads = parseBranchTips(tips)
	act.DefaultTip = heads[act.DefaultBranch]
	act.Commits = parseActivityLog(log)
	act.Worktrees = parseWorktrees(worktrees, repo, act.BranchTips)
	realVault, err := filepath.EvalSymlinks(vault)
	if err != nil {
		realVault = vault
	}
	for _, repoRel := range parsePorcelainPaths(status) {
		path := filepath.Join(repo, repoRel)
		rel, err := filepath.Rel(realVault, path)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			act.Dirty[filepath.ToSlash(rel)] = info.ModTime().UTC()
		}
	}
	if len(act.Worktrees) > 0 {
		args := []string{"for-each-ref", "--no-merged=" + act.DefaultBranch, "--format=%(refname:short)"}
		for _, wt := range act.Worktrees {
			args = append(args, "refs/heads/"+wt.Branch)
		}
		if out, err := activityGit(repo, args...); err == nil {
			for _, line := range strings.Split(out, "\n") {
				if line = strings.TrimSpace(line); line != "" {
					act.Unmerged[line] = true
				}
			}
		}
	}
	return act
}

// parseBranchTips reads `%(refname:short)\t%(committerdate:unix)\t%(objectname)`.
func parseBranchTips(out string) (map[string]time.Time, map[string]string) {
	tips, heads := map[string]time.Time{}, map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		parts := strings.Split(strings.TrimSpace(line), "\t")
		if len(parts) < 2 {
			continue
		}
		if sec, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64); err == nil {
			tips[parts[0]] = time.Unix(sec, 0).UTC()
		}
		if len(parts) > 2 {
			heads[parts[0]] = parts[2]
		}
	}
	return tips, heads
}

// parseActivityLog reads `%H\t%ct\t%P\t%S\t%s` lines.
func parseActivityLog(out string) []gitCommit {
	var commits []gitCommit
	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(line, "\t", 5)
		if len(parts) < 5 {
			continue
		}
		sec, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			continue
		}
		commits = append(commits, gitCommit{
			Hash: parts[0], At: time.Unix(sec, 0).UTC(), Parents: strings.Fields(parts[2]),
			Source: strings.TrimPrefix(parts[3], "refs/heads/"), Subject: parts[4],
		})
	}
	return commits
}

// parseWorktrees reads `git worktree list --porcelain`, keeping linked
// worktrees that are on a branch. The first entry is the main checkout.
func parseWorktrees(out, repo string, tips map[string]time.Time) []gitWorktree {
	var worktrees []gitWorktree
	first := true
	for _, block := range strings.Split(strings.TrimSpace(out), "\n\n") {
		var wt gitWorktree
		for _, line := range strings.Split(block, "\n") {
			switch {
			case strings.HasPrefix(line, "worktree "):
				wt.Path = strings.TrimPrefix(line, "worktree ")
			case strings.HasPrefix(line, "branch "):
				wt.Branch = strings.TrimPrefix(strings.TrimPrefix(line, "branch "), "refs/heads/")
			}
		}
		isMain := first || sameCanonicalProjectPath(wt.Path, repo)
		first = false
		if isMain || wt.Path == "" || wt.Branch == "" {
			continue
		}
		wt.TouchedAt = tips[wt.Branch]
		if t := worktreeIndexTime(wt.Path); t.After(wt.TouchedAt) {
			wt.TouchedAt = t
		}
		worktrees = append(worktrees, wt)
	}
	return worktrees
}

// worktreeIndexTime is the mtime of a linked worktree's index: git rewrites it
// whenever someone stages, commits, checks out or refreshes there.
func worktreeIndexTime(path string) time.Time {
	raw, err := os.ReadFile(filepath.Join(path, ".git"))
	if err != nil {
		return time.Time{}
	}
	gitdir := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(raw)), "gitdir:"))
	if gitdir == "" {
		return time.Time{}
	}
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(path, gitdir)
	}
	info, err := os.Stat(filepath.Join(gitdir, "index"))
	if err != nil {
		return time.Time{}
	}
	return info.ModTime().UTC()
}

// parsePorcelainPaths reads `git status --porcelain=v1 -z` paths (repo
// relative). A rename's source path follows its entry and is skipped.
func parsePorcelainPaths(out string) []string {
	var paths []string
	fields := strings.Split(out, "\x00")
	for i := 0; i < len(fields); i++ {
		entry := fields[i]
		if len(entry) < 4 {
			continue
		}
		paths = append(paths, entry[3:])
		if entry[0] == 'R' || entry[0] == 'C' {
			i++
		}
	}
	return paths
}

// ---- evidence ---------------------------------------------------------------

type activityEvidence struct {
	byTask map[string][]taskEvidence // open, not-in-review tasks; newest first
	landed []nowLanded
}

func (cfg lifecycleConfig) activeWindow() time.Duration {
	hours := cfg.ActiveHours
	if hours <= 0 {
		hours = defaultActiveHours
	}
	return time.Duration(hours) * time.Hour
}

// activityReadSince is how far back the git read reaches: the longer of the
// active window and the landed window.
func activityReadSince(now time.Time, cfg lifecycleConfig) time.Time {
	window := cfg.activeWindow()
	if window < landedWindow {
		window = landedWindow
	}
	return now.Add(-window)
}

// collectActivityEvidence turns the repo's activity into per-task in-flight
// evidence (git and file signals only; run, status and claim are nowRunning)
// and the landed-today list.
func collectActivityEvidence(tasks []Note, act repoActivity, now time.Time, cfg lifecycleConfig) activityEvidence {
	out := activityEvidence{byTask: map[string][]taskEvidence{}}
	window := cfg.activeWindow()
	known := map[string]bool{}
	byID := map[string]Note{}
	byPath := map[string]string{} // vault-relative path -> task ID
	for _, task := range tasks {
		id := stringField(task.Data, "id")
		if id == "" {
			continue
		}
		known[strings.ToUpper(id)] = true
		byID[strings.ToUpper(id)] = task
		if task.RelativePath != "" {
			byPath[task.RelativePath] = strings.ToUpper(id)
		}
	}
	eligible := func(id string) bool {
		task, ok := byID[id]
		if !ok {
			return false
		}
		status := nowRawStatus(task)
		return !nowTaskClosed(status) && status != "review"
	}
	recent := func(t time.Time) bool { return !t.IsZero() && now.Sub(t) <= window && !t.After(now.Add(time.Hour)) }
	add := func(id string, ev taskEvidence) {
		if eligible(id) && recent(ev.At) {
			out.byTask[id] = append(out.byTask[id], ev)
		}
	}
	byHash := map[string]gitCommit{}
	for _, commit := range act.Commits {
		byHash[commit.Hash] = commit
	}
	onDefault := reachableInWindow(byHash, act.DefaultTip)
	for _, commit := range act.Commits {
		branchTask := taskIDForBranch(commit.Source, known)
		label := commit.Source
		if onDefault[commit.Hash] {
			label = act.DefaultBranch // --source may name any branch that contains it
		}
		for _, id := range taskIDsInText(commit.Subject, known) {
			add(id, taskEvidence{Source: "commit", Detail: label, At: commit.At})
		}
		if branchTask != "" && !onDefault[commit.Hash] && !strings.HasPrefix(commit.Subject, "Merge ") {
			add(branchTask, taskEvidence{Source: "commit", Detail: commit.Source, At: commit.At})
		}
	}
	for branch, tip := range act.BranchTips {
		if id := taskIDForBranch(branch, known); id != "" {
			add(id, taskEvidence{Source: "commit", Detail: branch, At: tip})
		}
	}
	for _, wt := range act.Worktrees {
		if id := taskIDForBranch(wt.Branch, known); id != "" && act.Unmerged[wt.Branch] {
			add(id, taskEvidence{Source: "worktree", Detail: filepath.Base(wt.Path), At: wt.TouchedAt})
		}
	}
	for path, mtime := range act.Dirty {
		if id, ok := byPath[path]; ok {
			add(id, taskEvidence{Source: "edit", Detail: "uncommitted", At: mtime})
		}
	}
	for id, task := range byID {
		actor := stringField(task.Data, "updated_by")
		if t, ok := nowParseTime(stringField(task.Data, "updated_at")); ok && !maintenanceActor(actor) {
			add(id, taskEvidence{Source: "edit", Actor: actor, Detail: actor, At: t})
		}
	}
	for id, list := range out.byTask {
		sort.SliceStable(list, func(i, j int) bool { return list[i].At.After(list[j].At) })
		out.byTask[id] = list
	}
	out.landed = collectLanded(byID, known, act, byHash, now)
	return out
}

// reachableInWindow is every commit in byHash reachable from tip.
func reachableInWindow(byHash map[string]gitCommit, tip string) map[string]bool {
	seen := map[string]bool{}
	queue := []string{tip}
	for len(queue) > 0 {
		hash := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		commit, ok := byHash[hash]
		if !ok || seen[hash] {
			continue
		}
		seen[hash] = true
		queue = append(queue, commit.Parents...)
	}
	return seen
}

// collectLanded lists tasks closed in the last day and tasks named by a
// default-branch merge or commit in the last day, newest first, one row per task.
func collectLanded(byID map[string]Note, known map[string]bool, act repoActivity, byHash map[string]gitCommit, now time.Time) []nowLanded {
	best := map[string]nowLanded{}
	consider := func(row nowLanded, at time.Time) {
		if at.IsZero() || now.Sub(at) > landedWindow || at.After(now.Add(time.Hour)) {
			return
		}
		task := byID[row.ID]
		row.Title = stringField(task.Data, "title")
		row.Epic = strings.ToUpper(firstNonEmpty(wikiTarget(task.Data["epic"]), v7EpicFromTaskID(row.ID)))
		row.Open = !nowTaskClosed(nowRawStatus(task))
		row.At = at.UTC().Format(time.RFC3339)
		if row.How != "closed" && !row.Open {
			// Work naming a task closed before the window is a follow-up, not a landing.
			if closedAt, ok := nowParseTime(stringField(task.Data, "closed_at")); !ok || now.Sub(closedAt) > landedWindow {
				return
			}
		}
		if prev, ok := best[row.ID]; ok {
			// One row per task: its close wins, otherwise the newest landing.
			if prev.How == "closed" && row.How != "closed" || prev.How == row.How && prev.At >= row.At || prev.How != "closed" && row.How != "closed" && prev.At >= row.At {
				return
			}
		}
		best[row.ID] = row
	}
	for id, task := range byID {
		status := nowRawStatus(task)
		if status != "done" && status != "closed" {
			continue
		}
		if t, ok := nowParseTime(stringField(task.Data, "closed_at")); ok {
			consider(nowLanded{ID: id, How: "closed", Detail: stringField(task.Data, "closed_by")}, t)
		}
	}
	// Walk the default branch's first-parent chain inside the window.
	chain := map[string]bool{}
	for hash := act.DefaultTip; hash != ""; {
		commit, ok := byHash[hash]
		if !ok {
			break
		}
		chain[hash] = true
		hash = ""
		if len(commit.Parents) > 0 {
			hash = commit.Parents[0]
		}
	}
	for hash := range chain {
		commit := byHash[hash]
		if len(commit.Parents) < 2 {
			for _, id := range taskIDsLeading(commit.Subject, known) {
				consider(nowLanded{ID: id, How: "commit", Detail: act.DefaultBranch}, commit.At)
			}
			continue
		}
		branch := ""
		if m := mergeBranchPattern.FindStringSubmatch(commit.Subject); m != nil {
			branch = m[1]
		}
		ids := taskIDsInText(commit.Subject, known)
		if id := taskIDForBranch(branch, known); id != "" {
			ids = append(ids, id)
		}
		// Commits the merge brought in: walk its other parents inside the window.
		queue := append([]string{}, commit.Parents[1:]...)
		seen := map[string]bool{}
		for len(queue) > 0 {
			next := queue[0]
			queue = queue[1:]
			side, ok := byHash[next]
			if !ok || seen[next] || chain[next] {
				continue
			}
			seen[next] = true
			ids = append(ids, taskIDsLeading(side.Subject, known)...)
			queue = append(queue, side.Parents...)
		}
		for _, id := range uniqueStrings(ids) {
			consider(nowLanded{ID: id, How: "merged", Detail: firstNonEmpty(branch, act.DefaultBranch)}, commit.At)
		}
	}
	out := make([]nowLanded, 0, len(best))
	for _, row := range best {
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].At != out[j].At {
			return out[i].At > out[j].At
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// ---- text -------------------------------------------------------------------

// nowEvidenceText is the reason a task is in flight, e.g. "commit 24m ago on
// dpr-0014c" or "claimed by agent:x 2h ago".
func nowEvidenceText(source, detail, actor, since string, now time.Time) string {
	ago := nowAgo(since, now)
	switch source {
	case "run":
		return fmt.Sprintf("run by %s, started %s", nowActor(actor), ago)
	case "status":
		return fmt.Sprintf("in progress, %s, %s", nowActor(actor), ago)
	case "claim":
		return fmt.Sprintf("claimed by %s %s", nowActor(actor), ago)
	case "commit":
		if detail == "" {
			return "commit " + ago
		}
		return fmt.Sprintf("commit %s on %s", ago, detail)
	case "worktree":
		return fmt.Sprintf("worktree %s, touched %s", detail, ago)
	case "edit":
		if detail == "uncommitted" {
			return fmt.Sprintf("task file edited %s, uncommitted", ago)
		}
		return fmt.Sprintf("task edited by %s %s", nowActor(actor), ago)
	}
	return ago
}

func nowLandedText(row nowLanded, now time.Time) string {
	ago := nowAgo(row.At, now)
	switch row.How {
	case "closed":
		return "closed " + ago
	case "merged":
		return fmt.Sprintf("merged %s %s", row.Detail, ago)
	}
	return fmt.Sprintf("commit on %s %s", row.Detail, ago)
}
