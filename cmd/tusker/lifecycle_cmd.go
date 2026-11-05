package main

import (
	"path"
	"sort"
	"strings"
)

// The task lifecycle is four verbs: start, done, review and stop. They run
// on the task file and git alone (lifecycle_thin.go): no session, lease or
// receipt is needed, and an agent closes its own work when its checks pass.

// doneCmd records finished work: each selected task's checks run and the ones
// that pass close.
func doneCmd(args Args) error {
	vault, err := resolveVaultPath(args, false)
	if err != nil {
		return err
	}
	actor, err := requireArg(args, "by")
	if err != nil {
		return err
	}
	ids, err := doneCandidates(vault, args)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return tuskerError(errorMissingArg, "tusker done needs task IDs, --wave <W-ID>, or --since <git-ref>")
	}
	evidence, err := thinLoadCheckEvidence(v7RepoRoot(vault), args.String("check-evidence"))
	if err != nil {
		return tuskerError(errorInvalidArg, err.Error())
	}
	if len(evidence) > 0 && thinDirty(v7RepoRoot(vault), vault, nil) != "" {
		return tuskerError(errorInvalidArg, "importing check evidence requires a clean source checkout at HEAD; commit source changes first")
	}
	return thinDoneWithEvidence(vault, ids, actor, evidence)
}

// doneCandidates unions explicit IDs, wave members, and open tasks whose
// owned paths changed since a git ref. The ref form needs nothing from the
// agent that did the work: no trailer, claim or harness integration.
func doneCandidates(vault string, args Args) ([]string, error) {
	var ids []string
	for _, id := range strings.Fields(args.String("_pos")) {
		ids = append(ids, strings.TrimSpace(id))
	}
	idx, err := loadV7Index(vault)
	if err != nil {
		return nil, err
	}
	if waveID := strings.TrimSpace(args.String("wave")); waveID != "" {
		wave, ok := idx.Waves[waveID]
		if !ok {
			return nil, tuskerError(errorNotFound, "wave not found: "+waveID)
		}
		ids = append(ids, normalizeList(wave.Data["members"])...)
	}
	if since := strings.TrimSpace(args.String("since")); since != "" {
		changed, err := gitOutputTrim(v7RepoRoot(vault), "diff", "--name-only", since+"..HEAD")
		if err != nil {
			return nil, tuskerError(errorInvalidArg, "cannot list files changed since "+since+": "+err.Error())
		}
		files := strings.Fields(changed)
		var touched []string
		for id, task := range idx.Tasks {
			switch strings.ToLower(stringField(task.Data, "status")) {
			case "done", "cancelled", "superseded":
				continue
			}
			if adoptOwnedPathsTouched(normalizeList(task.Data["owned_paths"]), files) {
				touched = append(touched, id)
			}
		}
		sort.Strings(touched)
		ids = append(ids, touched...)
	}
	return uniqueStringsPreserveOrder(ids), nil
}

func adoptOwnedPathsTouched(owned, files []string) bool {
	for _, pattern := range owned {
		pattern = strings.TrimSuffix(strings.TrimPrefix(pattern, "./"), "/")
		for _, file := range files {
			if matched, _ := path.Match(pattern, file); matched || file == pattern || strings.HasPrefix(file, pattern+"/") {
				return true
			}
		}
	}
	return false
}

// startCmd records the caller as a task's owner. Background dispatch of a
// task or wave is off while the daemon is reworked.
func startCmd(args Args) error {
	id := strings.ToUpper(strings.TrimSpace(firstNonEmpty(args.String("id"), args.String("_pos0"))))
	if id == "" {
		return tuskerError(errorMissingArg, "Usage: tusker start <TASK-ID> --by <actor>")
	}
	if strings.HasPrefix(id, "W-") || args.Bool("background") {
		return errDaemonDisabled
	}
	vault, actor, err := lifecycleVaultActor(args)
	if err != nil {
		return err
	}
	return thinStart(vault, id, actor)
}

// reviewCmd records a reviewer's verdict: changes_requested sends the task to
// rework; pass closes a task waiting in review.
func reviewCmd(args Args) error {
	id := strings.ToUpper(strings.TrimSpace(firstNonEmpty(args.String("id"), args.String("_pos0"))))
	vault, actor, err := lifecycleVaultActor(args)
	if err != nil {
		return err
	}
	return thinReview(vault, id, actor, args.String("verdict"), args.String("summary"))
}

// stopCmd ends work without finishing it: it releases the task, sends it to
// rework (--failed), or cancels it (--cancel). A W- wave stops admitting work;
// --all stops every process Tusker started.
func stopCmd(args Args) error {
	if args.Bool("all") {
		return stopAllCmd(args)
	}
	id := strings.ToUpper(strings.TrimSpace(firstNonEmpty(args.String("id"), args.String("_pos0"))))
	if id == "" {
		return tuskerError(errorMissingArg, "Usage: tusker stop <TASK-ID|W-ID> --by <actor> [--failed|--cancel]")
	}
	args["id"] = id
	switch {
	case strings.HasPrefix(id, "W-"):
		return waveV7PauseCmd(args)
	case args.Bool("cancel"):
		return discardV7Cmd(args)
	}
	vault, actor, err := lifecycleVaultActor(args)
	if err != nil {
		return err
	}
	return thinStop(vault, id, actor, args.Bool("failed"))
}

func lifecycleVaultActor(args Args) (string, string, error) {
	vault, err := resolveVaultPath(args, false)
	if err != nil {
		return "", "", err
	}
	actor, err := requireArg(args, "by")
	return vault, actor, err
}
