package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"tusker/internal/docgraph"
)

// `tusker tidy` prints one harness-neutral brief that cleans up this repo's
// Tusker state: archive, triage the still-wanted list, docs, gc, commit. Any
// agent told "run `tusker tidy` and do what it says" can follow it; the same
// text is built here for every repo. `tusker tidy --run` hands the brief to a
// headless agent on the subscription (tidy.command, Opus by default), the way
// `tusker verify` launches its verifier.

// tidyDefaultCommand runs Claude Opus on the subscription with the tools the
// brief needs: tusker, read-only git plus add/commit/mv/rm, and file edits for
// docs consolidation. No push.
var tidyDefaultCommand = []string{
	"claude", "-p", "--model", "opus", "--output-format", "stream-json", "--verbose",
	"--allowedTools", "Read", "Grep", "Glob", "Edit", "Write",
	"Bash(tusker:*)", "Bash(git status:*)", "Bash(git log:*)", "Bash(git show:*)", "Bash(git diff:*)",
	"Bash(git add:*)", "Bash(git commit:*)", "Bash(git mv:*)", "Bash(git rm:*)", "Bash(git ls-files:*)",
	"Bash(rg:*)", "Bash(ls:*)", "Bash(mkdir:*)", "Bash(wc:*)",
}

type tidyCounts struct {
	Repo          string `json:"repo"`
	Tasks         int    `json:"tasks"`
	Active        int    `json:"active"`
	Dormant       int    `json:"dormant"`
	Closed        int    `json:"closed"`
	Cancelled     int    `json:"cancelled"`
	Parked        int    `json:"parked"`
	ParkedNoWhy   int    `json:"parked_without_reason"`
	StillWanted   int    `json:"still_wanted"`
	Waves         int    `json:"waves"`
	DormantWaves  int    `json:"dormant_waves"`
	ArchiveTasks  int    `json:"archivable_tasks"`
	ArchiveWaves  int    `json:"archivable_waves"`
	ArchiveHeld   int    `json:"archive_held"`
	Archived      int    `json:"archived"`
	DocsMigrated  bool   `json:"docs_migrated"`
	DocsCount     int    `json:"docs"`
	DocsErrors    int    `json:"docs_lint_errors"`
	ScratchBytes  int64  `json:"scratch_bytes"`
	ScratchReclm  int64  `json:"scratch_reclaimable_bytes"`
	SkillPath     string `json:"docs_skill"`
	lifecycle     lifecycleConfig
	archiveSample []archiveHold
}

func collectTidyCounts(vault string, now time.Time) (tidyCounts, error) {
	cfg := loadLifecycleConfig(vault)
	repo := v7RepoRoot(vault)
	counts := tidyCounts{Repo: repo, lifecycle: cfg}
	idx, err := loadV7Index(vault)
	if err != nil {
		return counts, err
	}
	for _, task := range idx.Tasks {
		counts.Tasks++
		if strings.EqualFold(stringField(task.Data, "status"), "cancelled") {
			counts.Cancelled++
		}
		switch taskLifecycle(task.Data, now, cfg) {
		case lifecycleActive:
			counts.Active++
		case lifecycleDormant:
			counts.Dormant++
		default:
			counts.Closed++
		}
		if thinStatus(task) == "idea" {
			counts.Parked++
			if strings.TrimSpace(stringField(task.Data, "park_reason")) == "" {
				counts.ParkedNoWhy++
			}
		}
		if taskStillWanted(task.Data, now, cfg) {
			counts.StillWanted++
		}
	}
	for _, wave := range idx.Waves {
		counts.Waves++
		if waveDormant(wave, idx.Tasks, now, cfg) {
			counts.DormantWaves++
		}
	}
	plan := planArchive(vault, idx, now, cfg)
	counts.ArchiveTasks, counts.ArchiveWaves = plan.counts()
	counts.ArchiveHeld = len(plan.Held)
	counts.Archived = len(idx.archive.IDs())
	if archived, err := listArchivedNotes(vault); err == nil {
		for _, note := range archived {
			if effectiveV7Kind(note.Data) == "task" && strings.EqualFold(stringField(note.Data, "status"), "cancelled") {
				counts.Cancelled++
			}
		}
	}
	if docsCfg, err := docgraph.LoadConfig(repo); err == nil && dirExists(filepath.Join(repo, "docs", "system")) && fileExists(filepath.Join(vault, "docs.yaml")) {
		counts.DocsMigrated = true
		if report, err := docgraph.Lint(repo, docsCfg, nil); err == nil {
			counts.DocsCount, counts.DocsErrors = report.Documents, len(report.Errors)
		}
	}
	if entries, err := scanScratchEntries(vault); err == nil {
		counts.ScratchBytes = totalScratchBytes(entries)
		if stale, _, err := planScratchReclaim(vault, entries, defaultScratchTTLDays*24*time.Hour, defaultScratchBudgetBytes, now); err == nil {
			counts.ScratchReclm = totalScratchBytes(stale)
		}
	}
	counts.SkillPath = tidyDocsSkillPath(repo)
	return counts, nil
}

// tidyDocsSkillPath finds an installed tusker-docs-consolidate skill.
func tidyDocsSkillPath(repo string) string {
	home, _ := os.UserHomeDir()
	for _, dir := range []string{
		filepath.Join(repo, ".agents", "skills"), filepath.Join(repo, ".claude", "skills"),
		filepath.Join(home, ".agents", "skills"), filepath.Join(home, ".claude", "skills"), filepath.Join(home, ".codex", "skills"),
	} {
		if path := filepath.Join(dir, "tusker-docs-consolidate", "SKILL.md"); fileExists(path) {
			return path
		}
	}
	return ""
}

func renderTidyBrief(c tidyCounts, now time.Time) string {
	cfg := c.lifecycle
	var b strings.Builder
	w := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	w("# Tidy this repo's Tusker state")
	w("")
	w("Repo: %s · %s · written by `tusker tidy` (rerun it for fresh numbers).", c.Repo, now.Format("2006-01-02"))
	w("Do the steps in order, in this checkout, on the default branch. Closed work is archived; open work is cancelled with evidence or parked with a reason, and cancelled work is then purged (deleted). Never push.")
	w("")
	w("## Now")
	w("- Tasks: %d live = %d active, %d dormant (open, untouched %d+ days), %d closed. %d parked (idea), %d of them without a reason.", c.Tasks, c.Active, c.Dormant, cfg.DormantDays, c.Closed, c.Parked, c.ParkedNoWhy)
	w("- Waves: %d live, %d dormant.", c.Waves, c.DormantWaves)
	w("- Archivable now: %d tasks and %d waves closed %d+ days ago (%d held back by an open wave, gate or escalation). Already archived: %d.", c.ArchiveTasks, c.ArchiveWaves, cfg.ArchiveDays, c.ArchiveHeld, c.Archived)
	w("- Cancelled and not yet purged: %d tasks.", c.Cancelled)
	w("- Still wanted?: %d open tasks untouched %d+ days need a decision.", c.StillWanted, cfg.StillWantedDays)
	if c.DocsMigrated {
		w("- Docs: docs/system has %d docs, %d lint errors (`tusker check --only docs`).", c.DocsCount, c.DocsErrors)
	} else {
		w("- Docs: not migrated (no docs/system or .tusker/docs.yaml).")
	}
	w("- Scratch: %s in .tusker/scratch, %s reclaimable.", humanBytes(c.ScratchBytes), humanBytes(c.ScratchReclm))
	w("")
	w("## 1. Archive closed work")
	if c.ArchiveTasks+c.ArchiveWaves == 0 {
		w("Nothing to archive. Skip to step 2.")
	} else {
		w("Run `tusker archive --dry-run`, read the plan, then `tusker archive --commit`.")
		w("It moves tasks closed %d+ days ago, and landed waves with all their members, to .tusker/archive/<YYYY-MM>/ and commits exactly the moved paths. Archived records stay readable (`tusker show <ID>`, `tusker list --archived`); dependencies on them stay satisfied; their IDs are never reused.", cfg.ArchiveDays)
	}
	w("")
	w("## 2. Decide the still-wanted list")
	if c.StillWanted == 0 {
		w("No open task is %d+ days untouched. Skip to step 3.", cfg.StillWantedDays)
	} else {
		w("Get the table: `tusker list --stale --json` (open tasks untouched %d+ days: status, epic, wave, updated_at, open dependents, and commits naming the ID in the subject vs only the body).", cfg.StillWantedDays)
		w("Work one epic at a time. For each task read the ticket (`tusker show <ID>`), then check the code and history (`git log --oneline --grep <ID>`, `rg` for the feature) before deciding:")
		w("- **Delivered** (the code does it; a commit names the ID in its subject, or you found the commit that did the work): `tusker stop <ID> --cancel --reason \"Delivered: <sha> <what landed>\"`.")
		w("- **Superseded or obsolete** (another task, decision or design replaced it): `tusker stop <ID> --cancel --reason \"Superseded by <ID or doc>: <why>\"` or `\"Obsolete: <why>\"`. Always name the replacement. A duplicate is `\"Duplicate of <ID>\"`.")
		w("- **Still wanted** (real work nobody is doing now): `tusker park <ID> --reason \"<why it waits and what would bring it back>\"`.")
		w("- **Unsure**: leave it unchanged and list it in your report with the question that would settle it.")
		w("Rules:")
		w("- Evidence before cancelling: a commit naming the ID in its subject is strong; a mention only in a body, a similar title or your memory is not. No evidence, no \"Delivered\".")
		w("- Batch decisions that share a reason: `tusker stop ID1 ID2 ... --cancel --reason \"...\"` and `tusker park ID1 ID2 ... --reason \"...\"`.")
		w("- Cancelling detaches open dependents by default and prints them; check each printed dependent still makes sense, and park or cancel it in the same pass. `--dependents discard` cancels the whole downstream chain; use it only when that chain is obsolete too.")
		w("- Never touch a task someone owns (`Owner:` in `tusker show`), one in review, or one touched in the last %d days. Never edit a task's body or acceptance to make it fit.", cfg.DormantDays)
		w("- Parked tasks already carrying a reason stay parked unless they are now delivered or obsolete.")
		w("- stop, park, archive and purge print every file they changed (gates and waves move as side effects); pass `--commit` to commit exactly those files, or commit them yourself with explicit paths.")
	}
	w("")
	w("## 3. Purge cancelled work")
	if c.Cancelled == 0 {
		w("No cancelled task is left. Skip to step 4.")
	} else {
		w("%d cancelled tasks (live and archived) are still on disk. After cancelling, delete them: `tusker purge --dry-run` prints the counts, then `tusker purge --by agent:<you> --commit`.", c.Cancelled)
		w("It deletes cancelled tasks for good with the waves, gates, escalations and links that only existed for them, validates the vault, and commits exactly the changed and deleted paths. IDs are never reused (.tusker/archive/purged.tsv); git keeps the history. It deletes every cancelled task, so add `--older-than <days>` to keep recent cancellations someone else may still want. It refuses done and open tasks.")
	}
	w("")
	w("## 4. Docs")
	skill := "the tusker-docs-consolidate skill"
	if c.SkillPath != "" {
		skill += " (" + c.SkillPath + ", with references/PLAYBOOK.md beside it)"
	} else {
		skill += " (install it with `tusker install --all-user-skills`)"
	}
	switch {
	case !c.DocsMigrated:
		w("This repo's knowledge is not in docs/system yet. Follow %s: phase 1 (inventory) and phase 2 (config), then stop and ask the owner to confirm the domains and topics before migrating anything.", skill)
	case c.DocsErrors > 0:
		w("Fix the %d docs lint errors (`tusker check --only docs` names each with its repair), following phase 7 of %s. Then `tusker docs map --staged` and commit the docs you touched.", c.DocsErrors, skill)
	default:
		w("Docs are migrated and lint clean. Nothing to do.")
	}
	w("")
	w("## 5. Scratch")
	w("`tusker gc` previews; `tusker gc --yes` reclaims scratch (and archives anything step 1 missed). Scratch is gitignored: nothing to commit.")
	w("")
	w("## 6. Commit")
	w("- Stage explicit paths only: `git add -- <path>...` or the `--commit` flags above. Never `git add -A`, `git add .`, a directory, `git stash`, or `--no-verify`.")
	w("- Uncommitted .tusker files from other sessions are normal; leave them alone unless your command changed them.")
	w("- Commit on the local default branch with a plain message. No AI attribution lines. Never push.")
	w("")
	w("## Report")
	w("End with: the numbers above before and after (rerun `tusker tidy`), how many tasks you cancelled as delivered, superseded/obsolete, parked, and left; the unsure list with one question each; and the commits you made.")
	return b.String()
}

func tidyCmd(args Args) error {
	vault, err := resolveVaultPath(args, false)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	counts, err := collectTidyCounts(vault, now)
	if err != nil {
		return err
	}
	brief := renderTidyBrief(counts, now)
	if args.Bool("run") {
		return tidyLaunch(vault, brief, now)
	}
	if args.Bool("json") {
		emitJSON(map[string]any{"ok": true, "counts": counts, "brief": brief})
		return nil
	}
	fmt.Print(brief)
	return nil
}

func loadTidyCommand(vault string) ([]string, error) {
	resolved, err := resolveTuskerConfig(vault)
	if err != nil {
		return nil, err
	}
	value, ok := lookupConfigValue(resolved.Raw, "tidy.command")
	if !ok {
		return tidyDefaultCommand, nil
	}
	list, isList := value.([]any)
	var command []string
	for _, item := range list {
		if s, isString := item.(string); isString && strings.TrimSpace(s) != "" {
			command = append(command, s)
		}
	}
	if !isList || len(command) == 0 || len(command) != len(list) {
		return nil, tuskerError(errorConfigInvalid, "tidy.command must be a non-empty list of strings, e.g. [claude, -p, --model, opus]")
	}
	return command, nil
}

// tidyLaunch starts the tidy agent detached, with the brief on stdin and its
// stdout as the transcript under .tusker/tidy/ (gitignored), and returns.
func tidyLaunch(vault, brief string, now time.Time) error {
	command, err := loadTidyCommand(vault)
	if err != nil {
		return err
	}
	dir := filepath.Join(vault, "tidy")
	if err := ensureDir(dir); err != nil {
		return err
	}
	if err := ensureVaultGitignoreLine(vault, "tidy/"); err != nil {
		return err
	}
	stamp := now.Format("20060102T150405Z")
	briefPath := filepath.Join(dir, stamp+".brief.md")
	transcriptPath := filepath.Join(dir, stamp+".jsonl")
	if err := writeText(briefPath, brief); err != nil {
		return err
	}
	stdin, err := os.Open(briefPath)
	if err != nil {
		return err
	}
	defer stdin.Close()
	out, err := os.Create(transcriptPath)
	if err != nil {
		return err
	}
	defer out.Close()
	errLog, err := os.Create(filepath.Join(dir, stamp+".stderr.log"))
	if err != nil {
		return err
	}
	defer errLog.Close()
	argv := append([]string{resolveVerifyBinary(command[0])}, command[1:]...)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = v7RepoRoot(vault)
	cmd.Env = verifyChildEnv(os.Environ())
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, out, errLog
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", argv[0], err)
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	repo := v7RepoRoot(vault)
	fmt.Printf("tidy: %s agent running in the background (pid %d); transcript %s\n", verifyModel(command), pid, repoRelative(repo, transcriptPath))
	return nil
}

// ensureVaultGitignoreLine appends line to the vault .gitignore when absent.
func ensureVaultGitignoreLine(vault, line string) error {
	path := filepath.Join(vault, ".gitignore")
	raw, _ := readText(path)
	for _, existing := range strings.Split(raw, "\n") {
		if strings.TrimSpace(existing) == line {
			return nil
		}
	}
	if raw != "" && !strings.HasSuffix(raw, "\n") {
		raw += "\n"
	}
	return writeText(path, raw+line+"\n")
}
