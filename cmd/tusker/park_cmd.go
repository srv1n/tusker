package main

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// `tusker park`, `tusker unpark`, the batch form of `tusker stop`, and the
// changed-file report (and --commit) shared with `tusker archive`.

// parkCmd: `tusker park <ID>... --reason <text> [--by <actor>] [--commit]`.
// A parked task is status idea with park_reason, parked_by, parked_at and the
// status it came from (parked_from); its readiness reads "parked".
func parkCmd(args Args) error {
	return batchTaskCmd(args, "park", func(vault, id, actor string) (string, error) {
		reason := strings.TrimSpace(args.String("reason"))
		if reason == "" {
			return "", tuskerError(errorMissingArg, "park requires --reason", withHint("say why the task is parked and what would bring it back, e.g. --reason \"waits for the desktop sync rewrite\""))
		}
		task, err := resolveV7Note(vault, id, "task")
		if err != nil {
			return "", err
		}
		status := thinStatus(task)
		if lifecycleTerminalStatus(status) {
			return "", tuskerError(errorInvalidTransition, id+" is "+status+"; only open tasks can be parked")
		}
		now := time.Now().UTC().Format(time.RFC3339)
		if _, _, err := mutateV7DocumentLocked(task.AbsolutePath, v7FrontmatterOrder["task"], func(data map[string]any, body string) (map[string]any, string, bool, error) {
			if current := strings.ToLower(stringField(data, "status")); current != "idea" {
				data["parked_from"] = current
			}
			data["park_reason"], data["parked_by"], data["parked_at"] = reason, actor, now
			data["updated_at"], data["updated_by"] = now, actor
			return data, body, true, nil
		}); err != nil {
			return "", err
		}
		if status != "idea" {
			if err := statusV7Cmd(Args{"vault": vault, "id": id, "status": "idea", "by": actor, "reason": "parked: " + reason, "quiet": "true", "force": args.String("force"), "local": args.String("local")}); err != nil {
				return "", err
			}
		} else if _, err := reconcileV7ControlProjections(vault, []string{id}, actor, "park:"+id); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s parked (was %s): %s", id, status, reason), nil
	})
}

// unparkCmd: `tusker unpark <ID>... [--status backlog|ready]`. The task goes
// back to the status it was parked from (backlog when unknown) and the park
// fields are cleared.
func unparkCmd(args Args) error {
	return batchTaskCmd(args, "unpark", func(vault, id, actor string) (string, error) {
		task, err := resolveV7Note(vault, id, "task")
		if err != nil {
			return "", err
		}
		if thinStatus(task) != "idea" {
			return "", tuskerError(errorInvalidTransition, id+" is "+thinStatus(task)+", not parked")
		}
		target := strings.ToLower(strings.TrimSpace(firstNonEmpty(args.String("status"), stringField(task.Data, "parked_from"), "backlog")))
		if target == "idea" || lifecycleTerminalStatus(target) {
			target = "backlog"
		}
		now := time.Now().UTC().Format(time.RFC3339)
		if _, _, err := mutateV7DocumentLocked(task.AbsolutePath, v7FrontmatterOrder["task"], func(data map[string]any, body string) (map[string]any, string, bool, error) {
			for _, key := range []string{"park_reason", "parked_by", "parked_at", "parked_from"} {
				delete(data, key)
			}
			data["updated_at"], data["updated_by"] = now, actor
			return data, body, true, nil
		}); err != nil {
			return "", err
		}
		if err := statusV7Cmd(Args{"vault": vault, "id": id, "status": target, "by": actor, "reason": "unparked", "quiet": "true", "force": args.String("force"), "local": args.String("local")}); err != nil {
			return "", fmt.Errorf("%s: park fields cleared but status %s refused: %w", id, target, err)
		}
		return fmt.Sprintf("%s unparked -> %s", id, target), nil
	})
}

// positionalIDs are every positional argument, upper-cased: `tusker stop A B`.
func positionalIDs(args Args) []string {
	var ids []string
	if id := strings.TrimSpace(args.String("id")); id != "" {
		ids = append(ids, strings.ToUpper(id))
	}
	for i := 0; ; i++ {
		value, ok := args[fmt.Sprintf("_pos%d", i)]
		if !ok {
			break
		}
		for _, part := range strings.Split(value, ",") {
			if part = strings.ToUpper(strings.TrimSpace(part)); part != "" {
				ids = append(ids, part)
			}
		}
	}
	return uniqueStrings(ids)
}

// batchTaskCmd runs one task operation per ID, keeps going after a failure,
// then prints every vault file the batch changed (waves and gates move as
// side effects) and, with --commit, commits exactly those files.
func batchTaskCmd(args Args, verb string, run func(vault, id, actor string) (string, error)) error {
	ids := positionalIDs(args)
	if len(ids) == 0 {
		return tuskerError(errorMissingArg, "Usage: tusker "+verb+" <TASK-ID>... [flags]", withHint("run `tusker help "+verb+"`"))
	}
	vault, err := resolveVaultPath(args, false)
	if err != nil {
		return err
	}
	actor, err := v7AgentDefaultActor(args, verb)
	if err != nil {
		return err
	}
	if err := ensureV7ControlMutation(vault, args); err != nil {
		return err
	}
	before := vaultTrackedSnapshot(vault)
	var failed []string
	for _, id := range ids {
		line, err := run(vault, id, actor)
		if err != nil {
			failed = append(failed, id)
			fmt.Fprintf(os.Stderr, "%s: %v\n", id, err)
			continue
		}
		if line != "" && !args.Bool("json") {
			fmt.Println(line)
		}
	}
	return reportChangedFiles(args, vault, before, fmt.Sprintf("tusker %s %s", verb, strings.Join(ids, " ")), len(ids), failed)
}

// reportChangedFiles prints (or emits as JSON) the vault files changed since
// before, commits them with --commit, and fails when any ID failed.
func reportChangedFiles(args Args, vault string, before map[string][sha256.Size]byte, message string, total int, failed []string) error {
	repo := v7RepoRoot(vault)
	changed := changedSince(vault, before)
	rel := make([]string, 0, len(changed))
	for _, path := range changed {
		rel = append(rel, repoRelative(repo, path))
	}
	var commit string
	var commitErr error
	if args.Bool("commit") && len(rel) > 0 {
		commit, commitErr = commitExplicitPaths(repo, rel, message)
	}
	if args.Bool("json") {
		emitJSON(map[string]any{"ok": len(failed) == 0 && commitErr == nil, "count": total, "failed": failed, "changed_files": rel, "commit": commit})
	} else {
		if len(rel) > 0 {
			fmt.Printf("Changed %d files:\n", len(rel))
			for _, path := range rel {
				fmt.Println("  " + path)
			}
			switch {
			case commit != "":
				fmt.Printf("Committed %s.\n", commit)
			case !args.Bool("commit"):
				fmt.Println("Commit them with explicit paths (`git add -- <files>`), or rerun with --commit.")
			}
		}
	}
	if commitErr != nil {
		return commitErr
	}
	if len(failed) > 0 {
		err := tuskerError(errorInvalidTransition, fmt.Sprintf("%d of %d failed: %s", len(failed), total, strings.Join(failed, " ")))
		if args.Bool("json") {
			return afterResultEmitted(err)
		}
		return err
	}
	return nil
}

// vaultTrackedSnapshot hashes the committed parts of the vault: work/,
// dashboards/, archive/ and top-level files.
func vaultTrackedSnapshot(vault string) map[string][sha256.Size]byte {
	out := map[string][sha256.Size]byte{}
	add := func(path string) {
		if raw, err := os.ReadFile(path); err == nil {
			out[path] = sha256.Sum256(raw)
		}
	}
	for _, dir := range []string{"work", "dashboards", archiveDirName} {
		_ = filepath.WalkDir(filepath.Join(vault, dir), func(path string, entry fs.DirEntry, err error) error {
			if err == nil && !entry.IsDir() {
				add(path)
			}
			return nil
		})
	}
	if entries, err := os.ReadDir(vault); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".md") {
				add(filepath.Join(vault, entry.Name()))
			}
		}
	}
	return out
}

// changedSince lists files added, changed or removed since before.
func changedSince(vault string, before map[string][sha256.Size]byte) []string {
	after := vaultTrackedSnapshot(vault)
	var changed []string
	for path, sum := range after {
		if old, ok := before[path]; !ok || old != sum {
			changed = append(changed, path)
		}
	}
	for path := range before {
		if _, ok := after[path]; !ok {
			changed = append(changed, path)
		}
	}
	sort.Strings(changed)
	return changed
}
