package main

import (
	"os"
	"path"
	"sort"
	"strings"
)

// The task lifecycle is four verbs: start, done, review and stop. They run
// on the task file and git alone (lifecycle_thin.go): no session, lease or
// receipt is needed, and an agent closes its own work when its checks pass.

// doneCmd records finished work. Nothing is rerun: the caller's checks
// already ran, so each selected task closes at the caller's HEAD, or lands in
// review when a requirement has no command check and no passing evidence.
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
	dir, _ := os.Getwd()
	err = thinDone(vault, ids, actor, thinDoneOptions{Log: strings.TrimSpace(args.String("log")), Dir: dir})
	verifyAfterDone(vault, ids)
	return err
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

// startCmd records the caller as a task's owner; it never refuses live work. Background dispatch of a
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
	ids := positionalIDs(args)
	if len(ids) == 0 {
		return tuskerError(errorMissingArg, "Usage: tusker stop <TASK-ID|W-ID>... --by <actor> [--failed|--cancel --reason <text>]")
	}
	if len(ids) == 1 && strings.HasPrefix(ids[0], "W-") {
		args["id"] = ids[0]
		return waveV7PauseCmd(args)
	}
	if args.Bool("cancel") && (args.Bool("dry-run") || args.Bool("dry_run")) {
		for _, id := range ids {
			one := copyArgsForInternalMutation(args)
			one["id"] = id
			if err := discardV7Cmd(one); err != nil {
				return err
			}
		}
		return nil
	}
	if args.Bool("cancel") && strings.TrimSpace(args.String("reason")) == "" {
		return tuskerError(errorMissingArg, "stop --cancel requires --reason", withHint("record why the work is abandoned: delivered elsewhere (name the commit), superseded (name the replacement) or obsolete"))
	}
	if !args.Bool("cancel") && strings.TrimSpace(firstNonEmpty(args.String("by"), args.String("actor"))) == "" {
		return tuskerError(errorMissingArg, "stop requires --by <actor>")
	}
	return batchTaskCmd(args, "stop", func(vault, id, actor string) (string, error) {
		if !args.Bool("cancel") {
			return "", thinStop(vault, id, actor, args.Bool("failed"))
		}
		one := copyArgsForInternalMutation(args)
		for key := range one {
			if strings.HasPrefix(key, "_pos") {
				delete(one, key)
			}
		}
		one["id"], one["vault"], one["by"] = id, vault, actor
		delete(one, "json")
		if args.Bool("json") {
			one["quiet"] = "true"
		}
		return "", discardV7Cmd(one)
	})
}

func lifecycleVaultActor(args Args) (string, string, error) {
	vault, err := resolveVaultPath(args, false)
	if err != nil {
		return "", "", err
	}
	actor, err := requireArg(args, "by")
	return vault, actor, err
}
