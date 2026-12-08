package main

import (
	"errors"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"
)

func scratchGCCmd(args Args) error {
	if args.Bool("help") {
		printGCHelp()
		return nil
	}
	vaultPath, err := resolveVaultPath(args, false)
	if err != nil {
		return err
	}
	if args.String("keep") != "" || args.String("unkeep") != "" {
		return scratchKeepCmd(vaultPath, args)
	}
	ttlDays, err := scratchGCTTLDays(args)
	if err != nil {
		return err
	}
	// The confirmation is parsed strictly: Args.Bool treats an unparseable value
	// as true, which would turn `--yes definitely-not` into a deletion.
	apply, err := scratchGCConfirmed(args)
	if err != nil {
		return err
	}
	ttl := time.Duration(ttlDays) * 24 * time.Hour
	now := time.Now()
	entries, err := scanScratchEntries(vaultPath)
	if err != nil {
		return scratchGCVaultError(vaultPath, err)
	}
	stale, cutoff, err := planScratchReclaim(vaultPath, entries, ttl, defaultScratchBudgetBytes, now)
	if err != nil {
		return scratchGCVaultError(vaultPath, err)
	}
	sort.Slice(stale, func(i, j int) bool { return stale[i].Bytes > stale[j].Bytes })
	total := totalScratchBytes(stale)

	var outcome scratchGCOutcome
	var applyErr error
	if apply {
		outcome, applyErr = applyScratchGC(vaultPath, stale, cutoff)
		if applyErr != nil {
			// Partial progress is real deletion; report it before failing.
			if !args.Bool("quiet") && !args.Bool("json") {
				printScratchGCOutcome(outcome)
			}
			return tuskerError("SCRATCH_GC_FAILED", fmt.Sprintf("scratch gc stopped after deleting %d of %d entries: %v", len(outcome.Deleted), len(stale), applyErr),
				withPath(outcome.Failed),
				withContext(scratchGCOutcomeJSON(outcome)))
		}
	}

	// gc also archives closed work (see archive_cmd.go): previewed in the dry
	// run, moved with --yes.
	archived, archiveErr := scratchGCArchive(vaultPath, args, apply)
	if archiveErr != nil {
		return archiveErr
	}
	if args.Bool("json") {
		payload := map[string]any{
			"ok": true, "vault": vaultPath, "dry_run": !apply, "ttl_days": ttlDays,
			"count": len(stale), "bytes": total, "entries": scratchEntriesJSON(stale, now),
			"archive": archived,
		}
		if apply {
			for key, value := range scratchGCOutcomeJSON(outcome) {
				payload[key] = value
			}
		}
		emitJSON(payload)
		return nil
	}
	if args.Bool("quiet") {
		return nil
	}
	if apply {
		printScratchGCOutcome(outcome)
		printScratchGCArchive(archived, apply)
		return nil
	}
	printScratchGCArchive(archived, apply)
	printScratchGCPlan(stale, now)
	fmt.Printf("%d scratch entries to reclaim (%s): idle past %dd, loose files past 1d, or closed-task scratch idle while scratch is over its %s budget. Re-run with --yes to apply.\n", len(stale), humanBytes(total), ttlDays, humanBytes(defaultScratchBudgetBytes))
	return nil
}

// printScratchGCPlan lists the plan grouped by reclaim reason, with a size per
// group.
func printScratchGCPlan(plan []scratchEntry, now time.Time) {
	for _, reason := range []string{scratchReasonClosedTask, scratchReasonHandNamed, scratchReasonLooseFile} {
		var group []scratchEntry
		for _, entry := range plan {
			if entry.Reason == reason {
				group = append(group, entry)
			}
		}
		if len(group) == 0 {
			continue
		}
		fmt.Printf("%s: %d entries, %s\n", reason, len(group), humanBytes(totalScratchBytes(group)))
		for _, entry := range group {
			fmt.Printf("- %s  %s  %dd old\n", entry.Name, humanBytes(entry.Bytes), int(now.Sub(entry.Newest).Hours()/24))
		}
	}
}

func scratchKeepCmd(vaultPath string, args Args) error {
	if args.String("keep") != "" && args.String("unkeep") != "" {
		return tuskerError(errorInvalidArg, "choose --keep or --unkeep")
	}
	id := strings.ToUpper(strings.TrimSpace(firstNonEmpty(args.String("keep"), args.String("unkeep"))))
	idx, err := loadV7Index(vaultPath)
	if err != nil {
		return err
	}
	task, ok := idx.Tasks[id]
	if !ok {
		return tuskerError(errorNotFound, "V7 task not found: "+id)
	}
	actor, err := v7AgentDefaultActor(args, "artifact retention")
	if err != nil {
		return err
	}
	data := cloneMap(task.Data)
	keep := args.String("keep") != ""
	if keep {
		data["artifacts_keep"] = true
	} else {
		delete(data, "artifacts_keep")
	}
	data["updated_at"], data["updated_by"] = time.Now().UTC().Format(time.RFC3339), actor
	data["state_rev"] = v7StateRev(data, task.Body)
	if _, err := saveV7DocumentCAS(task.AbsolutePath, data, task.Body, v7FrontmatterOrder["task"], stringField(task.Data, "state_rev")); err != nil {
		return err
	}
	if args.Bool("json") {
		emitJSON(map[string]any{"ok": true, "task": id, "keep": keep})
	}
	return nil
}

// scratchGCTTLDays rejects values that would overflow an int64 nanosecond
// time.Duration: past maxScratchTTLDays the cutoff wraps into the future and
// every entry looks stale.
func scratchGCTTLDays(args Args) (int64, error) {
	raw := strings.TrimSpace(args.String("ttl"))
	if raw == "" {
		return defaultScratchTTLDays, nil
	}
	days, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || days < 0 || days > maxScratchTTLDays {
		return 0, tuskerError(errorInvalidArg, fmt.Sprintf("--ttl must be a whole number of days between 0 and %d, got: %s", maxScratchTTLDays, raw))
	}
	return days, nil
}

// scratchGCConfirmed reads --yes strictly. A bare --yes means true; anything
// that is not boolean-like is an error rather than a silent deletion.
func scratchGCConfirmed(args Args) (bool, error) {
	raw, ok := args["yes"]
	if !ok {
		return false, nil
	}
	if strings.TrimSpace(raw) == "" {
		return true, nil
	}
	confirmed, err := parseBooleanArg(raw, true)
	if err != nil {
		return false, tuskerError(errorInvalidArg, fmt.Sprintf("--yes takes no value or one of true/false/yes/no/1/0, got: %s", raw))
	}
	return confirmed, nil
}

// scratchGCVaultError turns a refusal to authorize deletion into an operator
// message instead of a crash or a silent empty result.
func scratchGCVaultError(vaultPath string, err error) error {
	switch {
	case errors.Is(err, errNotTuskerVault):
		return tuskerError(errorInvalidArg, fmt.Sprintf("%s is not a recognized Tusker vault; refusing to delete anything under it", vaultPath),
			withHint("point --vault at a vault with work/tasks (or work/epics, work/gates) and one of WORKFLOW.md, SKILL.md, config.yaml, _system"))
	case errors.Is(err, errScratchRootUnsafe):
		return tuskerError(errorInvalidArg, fmt.Sprintf("%s/scratch is not a real directory; refusing to delete through it", vaultPath),
			withHint("a symlinked scratch root would redirect deletion outside the vault"))
	default:
		return err
	}
}

func scratchEntriesJSON(entries []scratchEntry, now time.Time) []map[string]any {
	items := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		items = append(items, map[string]any{
			"name":     entry.Name,
			"reason":   entry.Reason,
			"path":     entry.Path,
			"bytes":    entry.Bytes,
			"age_days": int(now.Sub(entry.Newest).Hours() / 24),
		})
	}
	return items
}

func scratchGCOutcomeJSON(outcome scratchGCOutcome) map[string]any {
	return map[string]any{
		"deleted":       scratchEntriesJSON(outcome.Deleted, time.Now()),
		"skipped":       scratchEntriesJSON(outcome.Skipped, time.Now()),
		"bytes_removed": outcome.Reclaimed,
		"failed_path":   outcome.Failed,
	}
}

func printScratchGCOutcome(outcome scratchGCOutcome) {
	fmt.Printf("Deleted %d scratch entries (%s of logical file size removed).\n", len(outcome.Deleted), humanBytes(outcome.Reclaimed))
	for _, entry := range outcome.Skipped {
		fmt.Printf("- kept %s: became active after planning\n", entry.Name)
	}
	if outcome.Failed != "" {
		fmt.Printf("Stopped at %s.\n", outcome.Failed)
	}
}

// humanBytes reports binary units. These are logical FileInfo sizes; hardlinks,
// sparse files, and open descriptors all make actual freed disk differ.
func humanBytes(n int64) string {
	const unit = 1024
	if n > -unit && n < unit {
		return fmt.Sprintf("%dB", n)
	}
	sign, value := "", float64(n)
	if value < 0 {
		sign, value = "-", -value
	}
	value /= unit
	exp := 0
	// Roll over at the point %.1f would round up to a full unit, so no output
	// ever reads "1024.0KiB".
	for value >= unit-0.05 && exp < 3 {
		value /= unit
		exp++
	}
	return fmt.Sprintf("%s%.1f%ciB", sign, value, "KMGT"[exp])
}

func printGCHelp() {
	fmt.Println(`Usage:
  tusker gc [--ttl <days>] [--yes] [--vault <path>] [--json] [--quiet]
  tusker gc --keep <TASK-ID> | --unkeep <TASK-ID>

Purpose:
  Sweep .tusker/scratch/ after the TTL: closed or discarded task folders,
  hand-named folders (<lane>/ and the like) idle past the TTL, and loose
  files at the scratch root idle over 1 day. While scratch is over its
  200MiB budget, released task folders idle for an hour may go too, largest
  first. Open tasks and pinned (--keep) tasks are never reclaimed. Scratch
  holds only regenerable logs and helper scripts, in
  .tusker/scratch/<TASK-ID>/ or .tusker/scratch/<lane>/; anything durable
  belongs in evidence. The daemon runs this sweep hourly for enabled
  projects. The dry run groups entries by reason with sizes.

Behavior:
  - default is dry-run; pass --yes to apply (--yes is the only apply flag)
	  - --ttl overrides the 7-day default; --ttl 0 purges eligible entries
  - staleness of an entry is the newest mtime found beneath it
  - the target must be a recognized Tusker vault or the command refuses
  - reported sizes are logical file sizes, not measured freed disk space
  - a failed deletion still reports what was already deleted, and exits non-zero

Examples:
  tusker gc
  tusker gc --ttl 7 --json
  tusker gc --yes`)
}

// sweepRegisteredScratch runs the default scratch sweep for every enabled
// project. Best effort: a failing project is logged and the rest still run.
func sweepRegisteredScratch(store *RuntimeStore, now time.Time) {
	projects, err := loadRegisteredProjects(store, registeredProjectLoadOptions{MetadataOnly: true})
	if err != nil {
		log.Printf("scratch retention: %v", err)
		return
	}
	for _, loaded := range projects {
		project := loaded.Project
		if !project.Enabled {
			continue
		}
		entries, err := scanScratchEntries(project.VaultRoot)
		if errors.Is(err, errNotTuskerVault) || err == nil && len(entries) == 0 {
			continue
		}
		var plan []scratchEntry
		var cutoff time.Time
		if err == nil {
			plan, cutoff, err = planScratchReclaim(project.VaultRoot, entries, defaultScratchTTLDays*24*time.Hour, defaultScratchBudgetBytes, now)
		}
		if err == nil && len(plan) > 0 {
			var outcome scratchGCOutcome
			outcome, err = applyScratchGCWithStore(store, project.VaultRoot, plan, cutoff)
			if len(outcome.Deleted) > 0 {
				log.Printf("scratch retention: project=%s deleted=%d bytes=%d", project.ProjectID, len(outcome.Deleted), outcome.Reclaimed)
			}
		}
		if err != nil {
			log.Printf("scratch retention: project=%s: %v", project.ProjectID, err)
		}
	}
}

type scratchGCArchiveResult struct {
	Tasks   int      `json:"tasks"`
	Waves   int      `json:"waves"`
	Held    int      `json:"held"`
	Days    int      `json:"days"`
	Changed []string `json:"changed_files,omitempty"`
}

func scratchGCArchive(vault string, args Args, apply bool) (scratchGCArchiveResult, error) {
	cfg := loadLifecycleConfig(vault)
	idx, err := loadV7Index(vault)
	if err != nil {
		return scratchGCArchiveResult{}, err
	}
	plan := planArchive(vault, idx, time.Now().UTC(), cfg)
	result := scratchGCArchiveResult{Held: len(plan.Held), Days: cfg.ArchiveDays}
	result.Tasks, result.Waves = plan.counts()
	if !apply || len(plan.Moves) == 0 {
		return result, nil
	}
	if err := ensureV7ControlMutation(vault, args); err != nil {
		return result, err
	}
	moved, err := applyArchive(plan)
	repo := v7RepoRoot(vault)
	for _, move := range moved {
		result.Changed = append(result.Changed, repoRelative(repo, move.From), repoRelative(repo, move.To))
	}
	return result, err
}

func printScratchGCArchive(result scratchGCArchiveResult, applied bool) {
	if result.Tasks+result.Waves == 0 {
		return
	}
	if applied {
		fmt.Printf("Archived %d tasks and %d waves closed %d+ days ago into .tusker/archive/ (%d paths changed; commit them with explicit paths).\n", result.Tasks, result.Waves, result.Days, len(result.Changed))
		return
	}
	fmt.Printf("%d tasks and %d waves closed %d+ days ago would be archived (tusker archive --dry-run lists them).\n", result.Tasks, result.Waves, result.Days)
}
