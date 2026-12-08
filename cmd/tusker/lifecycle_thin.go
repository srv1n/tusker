package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// The thin lifecycle. Tusker records work; it does not police it. Whoever did
// the work has already run its checks (locally, on a build box, or in a
// central gate), so `tusker done` reruns nothing: it records the commit and
// the actor's report and closes the task. The one gate: a requirement with no
// command check and no passing evidence (a pending manual proof) sends the
// task to review instead of done, naming what is missing. Other lanes' files,
// open gates and unfinished dependencies are noted, never refused.

// thinStart records actor as the task's owner. It never refuses live work:
// an open gate, an unfinished dependency or another owner of overlapping
// paths is printed as a note so the caller can decide.
func thinStart(vault, id, actor string) error {
	idx, err := loadV7Index(vault)
	if err != nil {
		return err
	}
	task, ok := idx.Tasks[id]
	if !ok {
		return tuskerError(errorNotFound, "task not found: "+id)
	}
	switch status := thinStatus(task); status {
	case "done", "cancelled", "superseded":
		return tuskerError(errorInvalidTransition, id+" is "+status)
	}
	for _, note := range thinBlockerNotes(idx, task, id) {
		fmt.Printf("note: %s\n", note)
	}
	owned := normalizeList(task.Data["owned_paths"])
	for otherID, other := range idx.Tasks {
		owner := stringField(other.Data, "owner")
		if otherID == id || owner == "" || owner == actor || v7TaskTerminal(other) {
			continue
		}
		if thinPathsOverlap(owned, normalizeList(other.Data["owned_paths"])) {
			fmt.Printf("note: %s overlaps %s, owned by %s\n", id, otherID, owner)
		}
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, _, err = mutateV7DocumentLocked(task.AbsolutePath, v7FrontmatterOrder["task"], func(data map[string]any, body string) (map[string]any, string, bool, error) {
		data["owner"], data["started_at"] = actor, now
		data["updated_at"], data["updated_by"] = now, actor
		return data, body, true, nil
	})
	if err != nil {
		return err
	}
	fmt.Printf("%s started by %s\n", id, actor)
	return emitV7Event(vault, id, "task", "claimed", actor, nil)
}

// thinBlockerNotes names an open blocking gate and unfinished hard
// dependencies. They are information for the caller, not refusals.
func thinBlockerNotes(idx v7Index, task Note, id string) []string {
	var notes []string
	if gate := thinOpenGate(idx, id); gate != "" {
		notes = append(notes, gate)
	}
	for _, edge := range v7TaskDependencyEdges(task, idx) {
		if edge.Hardness != v7DependencyHardnessHard {
			continue
		}
		dep, _ := idx.dependencyTask(edge.ID)
		if s := thinStatus(dep); s != "done" {
			notes = append(notes, "depends on "+edge.ID+", which is "+fallback(s, "missing"))
		}
	}
	return notes
}

// thinDoneOptions carries what the caller reports alongside done.
type thinDoneOptions struct {
	// Log is where the caller's passing run is kept (optional).
	Log string
	// Dir is the caller's working directory; a git worktree of the vault's
	// repository is recorded instead of the vault's own checkout.
	Dir string
}

// thinDone records each task as finished. It returns an error only for IDs
// that cannot be recorded at all (missing, cancelled); a task with unproven
// requirements lands in review and is not an error.
func thinDone(vault string, ids []string, actor string, opts thinDoneOptions) error {
	repo := thinCallerRepo(vault, opts.Dir)
	head, err := gitOutputTrim(repo, "rev-parse", "HEAD")
	if err != nil || head == "" {
		return tuskerError(errorInvalidTransition, "cannot resolve HEAD in "+repo)
	}
	// Each task prints its verdict first, then its notes, then the
	// acceptance rows. A refused task is reported once, in the error, with
	// one line per task and its reason.
	var refused []string
	for _, id := range ids {
		result, criteria, notes, err := thinDoneOne(vault, repo, head, id, actor, opts.Log)
		if err != nil {
			refused = append(refused, id+": "+err.Error())
			continue
		}
		fmt.Printf("%s %s\n", id, result)
		for _, note := range notes {
			fmt.Printf("note: %s: %s\n", id, note)
		}
		if criteria != "" {
			fmt.Print(criteria)
		}
	}
	if len(refused) > 0 {
		message := refused[0]
		if len(ids) > 1 {
			message = fmt.Sprintf("%d of %d tasks not recorded:\n%s", len(refused), len(ids), strings.Join(refused, "\n"))
		}
		return afterResultEmitted(tuskerError(errorInvalidArg, message))
	}
	return nil
}

func thinDoneOne(vault, repo, head, id, actor, logPath string) (string, string, []string, error) {
	idx, err := loadV7Index(vault)
	if err != nil {
		return "", "", nil, err
	}
	task, ok := idx.Tasks[id]
	if !ok {
		return "", "", nil, fmt.Errorf("task not found%s", nearestIDsSuffix(id, v7IndexIDs(idx, "task")))
	}
	switch status := thinStatus(task); status {
	case "done":
		return "already done", "", nil, nil
	case "cancelled", "superseded":
		return "", "", nil, fmt.Errorf("task is %s", status)
	}
	notes := thinBlockerNotes(idx, task, id)
	if owned := normalizeList(task.Data["owned_paths"]); len(owned) > 0 {
		if dirty := thinDirty(repo, vault, owned); dirty != "" {
			notes = append(notes, "uncommitted under owned paths (recorded at "+shortSHA(head)+" anyway): "+thinDirtySummary(dirty))
		}
	}
	report := "reported by " + actor + " at " + shortSHA(head)
	if logPath != "" {
		report += "; log " + logPath
	}
	rows := parseV7VerificationRows(task.Body)
	commands := 0
	for i, row := range rows {
		if command, ok := v7VerificationCommand(row.Check); ok && command != "" {
			commands++
			rows[i].Result, rows[i].Notes = "pass", report
		}
	}
	unproven := thinUnproven(task.Body, rows)
	now := time.Now().UTC().Format(time.RFC3339)
	_, _, err = mutateV7DocumentLocked(task.AbsolutePath, v7FrontmatterOrder["task"], func(data map[string]any, body string) (map[string]any, string, bool, error) {
		body = updateV7VerificationLedger(body, rows)
		data["updated_at"], data["updated_by"] = now, actor
		data["closed_commit"] = head
		delete(data, "owner")
		if len(unproven) > 0 {
			data["status"], data["readiness"], data["next_owner"] = "review", "waiting_on_review", "human:"+defaultActorName()
			data["next_action"] = "Prove " + strings.Join(unproven, "; ")
			return data, body, true, nil
		}
		data["status"], data["readiness"], data["next_owner"] = "done", "done", "none"
		data["closed_at"], data["closed_by"] = now, actor
		delete(data, "next_action")
		return data, body, true, nil
	})
	if err != nil {
		return "", "", nil, err
	}
	kind, result := "closed", fmt.Sprintf("done at %s", shortSHA(head))
	if commands > 0 {
		result += fmt.Sprintf(" (%d check%s %s)", commands, plural(commands), "reported passing")
	}
	if len(unproven) > 0 {
		kind, result = "review_requested", "review: needs proof for "+strings.Join(unproven, "; ")
	}
	if err := emitV7Event(vault, id, "task", kind, actor, map[string]any{"commit": head}); err != nil {
		return "", "", nil, err
	}
	if affected, err := v7TaskIDsForTaskControl(vault, id); err == nil {
		_, _ = reconcileV7ControlProjections(vault, affected, actor, "done:"+id)
	}
	if len(unproven) > 0 {
		// The projection writes a generic review action; name what is missing.
		_, _, _ = mutateV7DocumentLocked(task.AbsolutePath, v7FrontmatterOrder["task"], func(data map[string]any, body string) (map[string]any, string, bool, error) {
			data["next_action"] = "Prove " + strings.Join(unproven, "; ")
			return data, body, true, nil
		})
	}
	return result, thinCriteriaBlock(task.Body, unproven), notes, nil
}

// thinUnproven names requirements that nothing proves: an acceptance ID no
// row covers, or one covered only by rows that are not command checks and
// have not passed (or been waived). Command rows count as proven: done has
// just recorded them as reported passing.
func thinUnproven(body string, rows []v7VerificationRow) []string {
	ids := v7AcceptanceIDs(body)
	proven := map[string]bool{}
	pending := map[string][]string{}
	for _, row := range rows {
		covered := v7CoversToAcceptanceIDs(normalizeV7Covers(splitCSV(row.CoverText)), ids)
		_, isCommand := v7VerificationCommand(row.Check)
		ok := isCommand || row.Result == "pass" || row.Result == "waived"
		for _, cover := range covered {
			if ok {
				proven[cover] = true
			} else {
				pending[cover] = append(pending[cover], strings.TrimSpace(row.Check))
			}
		}
	}
	var out []string
	for _, id := range ids {
		if proven[id] {
			continue
		}
		if checks := pending[id]; len(checks) > 0 {
			out = append(out, id+" ("+strings.Join(checks, ", ")+")")
		} else {
			out = append(out, id+" (no check)")
		}
	}
	return out
}

// thinCallerRepo is the checkout done records: the caller's own git worktree
// when it belongs to the vault's repository, else the vault's checkout.
func thinCallerRepo(vault, dir string) string {
	repo := v7RepoRoot(vault)
	if dir == "" {
		return repo
	}
	top, err := gitOutputTrim(dir, "rev-parse", "--show-toplevel")
	if err != nil || top == "" || top == repo {
		return repo
	}
	mine, err1 := gitOutputTrim(dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	theirs, err2 := gitOutputTrim(repo, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err1 != nil || err2 != nil || mine != theirs {
		return repo
	}
	return top
}

// thinReview records a reviewer's verdict. changes_requested sends the task
// back to rework with the summary; pass closes a task waiting in review.
func thinReview(vault, id, actor, verdict, summary string) error {
	task, err := resolveV7Note(vault, id, "task")
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, _, err = mutateV7DocumentLocked(task.AbsolutePath, v7FrontmatterOrder["task"], func(data map[string]any, body string) (map[string]any, string, bool, error) {
		switch verdict {
		case "changes_requested":
			data["status"], data["readiness"] = "rework", "ready"
			data["next_owner"], data["next_action"] = "agent", "Address the review: "+summary
			delete(data, "owner")
			body = strings.TrimRight(body, "\n") + fmt.Sprintf("\n\n## Review %s\n\nChanges requested by %s: %s\n", now[:10], actor, summary)
		case "pass":
			if !strings.EqualFold(stringField(data, "status"), "review") {
				return data, body, false, nil
			}
			data["status"], data["readiness"], data["closed_at"], data["closed_by"] = "done", "done", now, actor
		default:
			return data, body, false, tuskerError(errorInvalidArg, "--verdict must be pass or changes_requested")
		}
		data["updated_at"], data["updated_by"] = now, actor
		return data, body, true, nil
	})
	if err != nil {
		return err
	}
	fmt.Printf("%s %s by %s\n", id, verdict, actor)
	kind := "review_passed"
	if verdict == "changes_requested" {
		kind = "review_failed"
	}
	return emitV7Event(vault, id, "task", kind, actor, map[string]any{"verdict": verdict, "summary": summary})
}

// thinStop releases the caller's ownership; --failed also sends the task to
// rework so the next session sees it needs another pass.
func thinStop(vault, id, actor string, failed bool) error {
	task, err := resolveV7Note(vault, id, "task")
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, _, err = mutateV7DocumentLocked(task.AbsolutePath, v7FrontmatterOrder["task"], func(data map[string]any, body string) (map[string]any, string, bool, error) {
		delete(data, "owner")
		if failed {
			data["status"], data["next_owner"], data["next_action"] = "rework", "agent", "Retry the task; the last attempt failed."
		}
		data["updated_at"], data["updated_by"] = now, actor
		return data, body, true, nil
	})
	if err != nil {
		return err
	}
	fmt.Printf("%s released by %s\n", id, actor)
	return emitV7Event(vault, id, "task", "claim_released", actor, map[string]any{"failed": failed})
}

// thinOpenGate names the first open blocking gate on the task and what the
// person has to do, or returns "".
func thinOpenGate(idx v7Index, id string) string {
	for _, gate := range sortedV7Gates(idx) {
		if !v7GateTouchesTask(gate, id) || !boolField(gate.Data, "blocking") || !strings.EqualFold(stringField(gate.Data, "status"), "open") {
			continue
		}
		return fmt.Sprintf("waiting on %s (%s): %s", stringField(gate.Data, "id"), fallback(stringField(gate.Data, "owner"), "a person"), fallback(stringField(gate.Data, "action"), stringField(gate.Data, "title")))
	}
	return ""
}

func thinStatus(task Note) string {
	return strings.ToLower(strings.TrimSpace(stringField(task.Data, "status")))
}

// thinDirty lists uncommitted changes, limited to paths when given. Tusker's
// own vault files are excluded: done rewrites them itself.
func thinDirty(repo, vault string, paths []string) string {
	args := []string{"status", "--porcelain", "--", "."}
	if len(paths) > 0 {
		args = append(args[:3], paths...)
	}
	if rel, err := filepath.Rel(repo, vault); err == nil && !strings.HasPrefix(rel, "..") {
		args = append(args, ":(exclude)"+filepath.ToSlash(rel))
	}
	out, err := gitOutputTrim(repo, args...)
	if err != nil {
		return "git status failed: " + err.Error()
	}
	return out
}

func thinPathsOverlap(a, b []string) bool {
	for _, x := range a {
		x = strings.TrimSuffix(strings.TrimPrefix(x, "./"), "/")
		for _, y := range b {
			y = strings.TrimSuffix(strings.TrimPrefix(y, "./"), "/")
			if x == y || strings.HasPrefix(x, y+"/") || strings.HasPrefix(y, x+"/") {
				return true
			}
		}
	}
	return false
}

func shortSHA(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

// shortRev shows a state revision as 8 hex characters.
func shortRev(rev string) string {
	return shortSHA(strings.TrimPrefix(rev, "sha256:"))
}

// thinDirtySummary turns `git status --porcelain` output into one line: the
// file count and the first three paths.
func thinDirtySummary(porcelain string) string {
	lines := strings.Split(strings.TrimSpace(porcelain), "\n")
	var names []string
	for _, line := range lines {
		if f := strings.Fields(line); len(f) > 1 {
			names = append(names, f[len(f)-1])
		}
	}
	if len(names) == 0 {
		return strings.TrimSpace(porcelain)
	}
	shown := names
	if len(shown) > 3 {
		shown = shown[:3]
	}
	more := ""
	if len(names) > 3 {
		more = fmt.Sprintf(" +%d more", len(names)-3)
	}
	return fmt.Sprintf("%d file%s: %s%s", len(names), plural(len(names)), strings.Join(shown, ", "), more)
}
