package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// The thin lifecycle. A task is finished when its command checks exit 0 on
// the committed tree: whoever did the work runs `tusker done` and the task
// closes. No session or machine-global proof state is needed; the task file
// and git are the record. A person is pulled in only through an open blocking
// gate on the task (credentials, OAuth, a purchase), never to accept routine
// work.

// thinStart records actor as the task's owner. It refuses only what would
// waste the work: an open blocking gate, an unfinished hard dependency, or a
// live owner of overlapping paths.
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
	if gate := thinOpenGate(idx, id); gate != "" {
		return tuskerError(errorInvalidTransition, gate)
	}
	for _, edge := range v7TaskDependencyEdges(task, idx) {
		if edge.Hardness != v7DependencyHardnessHard {
			continue
		}
		if s := thinStatus(idx.Tasks[edge.ID]); s != "done" && s != "review" {
			return tuskerError(errorInvalidTransition, id+" depends on "+edge.ID+", which is "+fallback(s, "missing"))
		}
	}
	owned := normalizeList(task.Data["owned_paths"])
	for otherID, other := range idx.Tasks {
		owner := stringField(other.Data, "owner")
		if otherID == id || owner == "" || owner == actor || v7TaskTerminal(other) {
			continue
		}
		if thinPathsOverlap(owned, normalizeList(other.Data["owned_paths"])) {
			return tuskerError(errorInvalidTransition, id+" overlaps "+otherID+", owned by "+owner)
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

// thinDone runs each task's checks and closes the ones that pass. Tasks are
// tried in rounds so a dependency closes before its dependents, whatever
// order the IDs arrive in.
func thinDone(vault string, ids []string, actor string) error {
	return thinDoneWithEvidence(vault, ids, actor, nil)
}

func thinDoneWithEvidence(vault string, ids []string, actor string, evidence map[string]thinCheck) error {
	results := map[string]string{}
	ran := evidence
	if ran == nil {
		ran = map[string]thinCheck{}
	}
	closed := map[string]bool{}
	pending := ids
	for len(pending) > 0 {
		var retry []string
		for _, id := range pending {
			reason, err := thinDoneOneWithChecks(vault, id, actor, ran)
			switch {
			case err == nil:
				closed[id], results[id] = true, reason
			case strings.HasPrefix(err.Error(), "depends on "):
				retry, results[id] = append(retry, id), "skipped: "+err.Error()
			default:
				results[id] = "refused: " + err.Error()
			}
		}
		if len(retry) == len(pending) {
			break
		}
		pending = retry
	}
	for _, id := range ids {
		fmt.Printf("%-12s %s\n", id, results[id])
	}
	if len(closed) < len(ids) {
		var reasons []string
		for _, id := range ids {
			if !closed[id] {
				reasons = append(reasons, id+": "+results[id])
			}
		}
		return afterResultEmitted(tuskerError(errorEvidenceGate, "tasks did not close:\n"+strings.Join(reasons, "\n")))
	}
	return nil
}

func thinDoneOne(vault, id, actor string) (string, error) {
	return thinDoneOneWithChecks(vault, id, actor, map[string]thinCheck{})
}

func thinDoneOneWithChecks(vault, id, actor string, shared map[string]thinCheck) (string, error) {
	idx, err := loadV7Index(vault)
	if err != nil {
		return "", err
	}
	task, ok := idx.Tasks[id]
	if !ok {
		return "", fmt.Errorf("task not found")
	}
	switch status := thinStatus(task); status {
	case "done":
		return "already done", nil
	case "cancelled", "superseded":
		return "", fmt.Errorf("task is %s", status)
	}
	if gate := thinOpenGate(idx, id); gate != "" {
		return "", fmt.Errorf("%s", gate)
	}
	for _, edge := range v7TaskDependencyEdges(task, idx) {
		if edge.Hardness == v7DependencyHardnessHard && thinStatus(idx.Tasks[edge.ID]) != "done" {
			return "", fmt.Errorf("depends on %s, which is not done", edge.ID)
		}
	}
	// Only the task's own owned paths must be committed. Other lanes'
	// uncommitted files and commits never block a close; a task with no
	// owned_paths is closed on its checks alone.
	repo := v7RepoRoot(vault)
	owned := normalizeList(task.Data["owned_paths"])
	if len(owned) > 0 {
		if dirty := thinDirty(repo, vault, owned); dirty != "" {
			return "", fmt.Errorf("uncommitted changes in owned paths; commit first:\n%s", dirty)
		}
	}
	head, err := gitOutputTrim(repo, "rev-parse", "HEAD")
	if err != nil || head == "" {
		return "", fmt.Errorf("cannot resolve committed HEAD: %v", err)
	}
	rows := parseV7VerificationRows(task.Body)
	timeout := v7VerificationSettingsFor(vault).timeout
	ran := map[string]bool{}
	var failed []string
	for i, row := range rows {
		command, ok := v7VerificationCommand(row.Check)
		if !ok || command == "" {
			continue
		}
		ran[command] = true
		// Identical commands run once per done invocation and HEAD.
		key := head + "\x00" + command
		check, seen := shared[key]
		if !seen {
			check = thinRunCheck(repo, command, timeout)
			shared[key] = check
		}
		if check.exit == 0 {
			rows[i].Result, rows[i].Notes = "pass", fmt.Sprintf("exit 0 in %s at %s", check.took, shortSHA(head))
			if check.evidence != "" {
				rows[i].Notes += "; evidence attested by " + actor + ": " + check.evidence
			}
			continue
		}
		log := filepath.Join(vault, "scratch", id, fmt.Sprintf("check-%d.log", i+1))
		if err := os.MkdirAll(filepath.Dir(log), 0o755); err == nil {
			_ = os.WriteFile(log, check.output, 0o644)
		}
		rows[i].Result, rows[i].Notes = "fail", fmt.Sprintf("exit %d at %s; log %s", check.exit, shortSHA(head), log)
		failed = append(failed, fmt.Sprintf("  %s (exit %d) — %s\n%s", command, check.exit, log, thinTail(check.output, 15)))
	}
	if len(owned) > 0 {
		changed := thinDirty(repo, vault, owned)
		if after, _ := gitOutputTrim(repo, "rev-parse", "HEAD"); changed == "" && after != head {
			changed, _ = gitOutputTrim(repo, append([]string{"diff", "--name-only", head, after, "--"}, owned...)...)
		}
		if changed != "" {
			return "", fmt.Errorf("owned paths changed while checks ran; commit the affected work and rerun:\n%s", changed)
		}
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, _, err = mutateV7DocumentLocked(task.AbsolutePath, v7FrontmatterOrder["task"], func(data map[string]any, body string) (map[string]any, string, bool, error) {
		if body != task.Body || stringField(data, "state_rev") != stringField(task.Data, "state_rev") {
			return data, body, false, fmt.Errorf("task contract changed while checks ran; rerun with the current contract")
		}
		body = updateV7VerificationLedger(body, rows)
		data["updated_at"], data["updated_by"] = now, actor
		if len(failed) > 0 {
			return data, body, true, nil
		}
		data["status"], data["readiness"], data["next_owner"] = "done", "done", "none"
		data["closed_at"], data["closed_by"], data["closed_commit"] = now, actor, head
		delete(data, "owner")
		return data, body, true, nil
	})
	if err != nil {
		return "", err
	}
	if len(failed) > 0 {
		return "", fmt.Errorf("checks failed:\n%s", strings.Join(failed, "\n"))
	}
	if err := emitV7Event(vault, id, "task", "closed", actor, map[string]any{"commit": head}); err != nil {
		return "", err
	}
	if affected, err := v7TaskIDsForTaskControl(vault, id); err == nil {
		_, _ = reconcileV7ControlProjections(vault, affected, actor, "done:"+id)
	}
	if len(ran) == 0 {
		return "done (no command checks)", nil
	}
	return fmt.Sprintf("done (checks passed: %d, at %s)", len(ran), shortSHA(head)), nil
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

type thinCheck struct {
	exit     int
	took     time.Duration
	output   []byte
	evidence string
}

// thinRunCheck runs one check command in the repo with the caller's own
// environment, killing its whole process group at the timeout.
func thinRunCheck(repo, command string, timeout time.Duration) thinCheck {
	started := time.Now()
	var out bytes.Buffer
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Dir, cmd.Stdout, cmd.Stderr = repo, &out, &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return thinCheck{exit: 127, output: []byte(err.Error())}
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	exit := 0
	select {
	case err := <-done:
		if exitErr, ok := err.(*exec.ExitError); ok {
			exit = exitErr.ExitCode()
		} else if err != nil {
			exit = 1
		}
	case <-time.After(timeout):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done
		exit = 124
		fmt.Fprintf(&out, "\ntimed out after %s\n", timeout)
	}
	return thinCheck{exit: exit, took: time.Since(started).Round(time.Second), output: out.Bytes()}
}

func thinTail(output []byte, n int) string {
	lines := strings.Split(strings.TrimRight(string(output), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return "    " + strings.Join(lines, "\n    ")
}

func shortSHA(sha string) string {
	if len(sha) > 10 {
		return sha[:10]
	}
	return sha
}
