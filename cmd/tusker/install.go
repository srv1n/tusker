package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	skillbundle "tusker/skills/tusker"
)

const (
	currentSkillInstallDir = "tusker"
	skillInstallModeCopy   = "copy"
	skillInstallModeLink   = "symlink"
)

type repoPointerUpdate struct {
	path   string
	action string
}

type skillInstallResult struct {
	path string
	mode string
}

func syncRepoContractWithReport(args Args) ([]string, error) {
	repoPath, err := requirePathArg(args, "repo")
	if err != nil {
		return nil, err
	}
	overwrite := args.Bool("force")
	var report []string
	if err := writeEmbeddedTree("repo-contract", repoPath, overwrite, &report); err != nil {
		return nil, err
	}
	if path, created, err := ensureFeedbackReadmeForRepoVault(repoPath, args.String("vault")); err != nil {
		return nil, err
	} else if created {
		report = append(report, "Created "+path)
	}
	var pointerUpdates []repoPointerUpdate
	if !args.Bool("skip-pointers") {
		pointerUpdates, err = upsertRepoTuskerPointers(repoPath, args.String("vault"))
		if err != nil {
			return nil, err
		}
	}
	if warning := repoAgentGuidanceFlatteningWarning(repoPath, args.String("vault"), pointerUpdates); warning != "" {
		report = append(report, "Warning: "+warning)
	}
	var pointerReport []string
	for _, update := range pointerUpdates {
		pointerReport = append(pointerReport, fmt.Sprintf("%s %s", capitalize(update.action), update.path))
	}
	for _, line := range append(report, pointerReport...) {
		fmt.Println(line)
	}
	if len(report) == 0 && len(pointerReport) == 0 {
		fmt.Printf("No repo-contract files changed in %s\n", repoPath)
	}
	return report, nil
}

func updateCmd(args Args) error {
	return updateCmdWithBinaryPreflight(args, preflightInstallBinary)
}

func updateCmdWithBinaryPreflight(args Args, preflight func(Args) error) error {
	if args.Bool("help") {
		printUpdateHelp()
		return nil
	}
	if args.Bool("bin") && !args.Bool("no-bin") {
		if err := preflight(args); err != nil {
			return err
		}
	}

	consent := manageInstructions(manageInstructionsNone)
	if !args.Bool("skills-only") {
		var err error
		if consent, err = resolveManageInstructions(args, os.Stdin, isTTY(os.Stdin) && isTTY(os.Stdout)); err != nil {
			return err
		}
	}
	if args.Bool("dry-run") {
		return installInstructionBlocks(args, consent, true)
	}

	updatedSkills := []string{}
	destinations := []string{}
	repoRoot := ""
	userSkillSelection := args.Bool("all-user-skills") || args.Bool("refresh-existing-user-skills") || args.Bool("codex-user") || args.Bool("claude-user")
	existingSkills := []string{}
	if !args.Bool("repo-only") && (args.Bool("all-user-skills") || args.Bool("refresh-existing-user-skills")) {
		existingSkills = existingUserSkillDestinations()
		destinations = append(destinations, existingSkills...)
	}
	if !args.Bool("repo-only") && args.Bool("codex-user") {
		destinations = append(destinations, defaultCodexUserSkillDestination())
	}
	if !args.Bool("repo-only") && args.Bool("claude-user") {
		destinations = append(destinations, filepath.Join(userHomeDir(), ".claude", "skills", currentSkillInstallDir))
	}
	if !args.Bool("repo-only") && !userSkillSelection {
		existingSkills = existingUserSkillDestinations()
	}
	if repoPath := strings.TrimSpace(args.String("repo")); repoPath != "" {
		var err error
		repoRoot, err = filepath.Abs(repoPath)
		if err != nil {
			return err
		}
		destinations = append(destinations,
			filepath.Join(repoRoot, ".agents", "skills", currentSkillInstallDir),
			filepath.Join(repoRoot, ".claude", "skills", currentSkillInstallDir),
		)
	} else if args.Bool("repo-only") {
		return tuskerError(errorMissingArg, "--repo is required with --repo-only", withContext(map[string]any{"arg": "--repo"}))
	}
	destinations = uniqueInstallDestinations(destinations)

	installedSkillModes := map[string]string{}
	companions := []companionInstall{}
	for _, destination := range destinations {
		mode, err := skillInstallModeForDestination(args, destination, repoRoot)
		if err != nil {
			return err
		}
		if err := installSkillPayloadWithModeFrom(destination, mode, args.String("source")); err != nil {
			return err
		}
		updatedSkills = append(updatedSkills, destination)
		installedSkillModes[destination] = mode
		installed, err := installCompanionSkills(destination, mode, args.String("source"), repoRoot)
		if err != nil {
			return err
		}
		companions = append(companions, installed...)
	}

	pointerUpdates := []repoPointerUpdate{}
	feedbackReadme := ""
	guidanceWarning := ""
	// --skills-only regenerates the repo packages and nothing else: no
	// AGENTS.md/CLAUDE.md pointer edits and no feedback README.
	if repoRoot != "" && !args.Bool("skills-only") {
		var err error
		pointerUpdates, err = upsertRepoTuskerPointers(repoRoot, "")
		if err != nil {
			return err
		}
		guidanceWarning = repoAgentGuidanceFlatteningWarning(repoRoot, "", pointerUpdates)
		path, created, err := ensureFeedbackReadmeForRepo(repoRoot)
		if err != nil {
			return err
		}
		if created {
			feedbackReadme = path
		}
	}

	binaryUpdated := false
	if args.Bool("bin") && !args.Bool("no-bin") {
		if err := installBinarySymlink(args); err != nil {
			return err
		}
		binaryUpdated = true
	}
	instructionChanges, err := installInstructionBlocksQuiet(args, consent)
	if err != nil {
		return err
	}

	if args.Bool("json") {
		emitJSON(map[string]any{
			"ok":                   true,
			"binary_updated":       binaryUpdated,
			"updated_skills":       updatedSkills,
			"skill_modes":          installedSkillModes,
			"updated_pointers":     repoPointerUpdatePaths(pointerUpdates),
			"feedback_readme":      nullIfEmptyString(feedbackReadme),
			"guidance_warning":     nullIfEmptyString(guidanceWarning),
			"skill_source":         nullIfEmptyString(args.String("skill-source")),
			"skill_source_kind":    nullIfEmptyString(args.String("skill-source-kind")),
			"existing_user_skills": existingSkills,
			"companion_skills":     companions,
			"manage_instructions":  string(consent),
			"instruction_blocks":   instructionChanges,
		})
		return nil
	}

	for _, destination := range updatedSkills {
		fmt.Printf("Updated Tusker skill at %s (%s)\n", destination, installedSkillModes[destination])
	}
	for _, companion := range companions {
		if companion.Mode == "skipped" {
			fmt.Printf("Skipped companion skill %s: this repo commits its skills as copies and does not track it\n", companion.Path)
		} else if companion.LinkTo != "" {
			fmt.Printf("Kept linked skill at %s -> %s\n", companion.Path, companion.LinkTo)
		} else {
			fmt.Printf("Updated companion skill at %s (%s)\n", companion.Path, companion.Mode)
		}
	}
	for _, update := range pointerUpdates {
		fmt.Printf("%s %s\n", capitalize(update.action), update.path)
	}
	if feedbackReadme != "" {
		fmt.Printf("Created %s\n", feedbackReadme)
	}
	if guidanceWarning != "" {
		fmt.Printf("Warning: %s\n", guidanceWarning)
	}
	for _, change := range instructionChanges {
		fmt.Printf("%s Tusker instruction block in %s\n", capitalize(change.Action), change.Path)
	}
	if !args.Bool("repo-only") && !userSkillSelection {
		printUserSkillRefreshGuidance("update", existingSkills)
	} else if len(updatedSkills) == 0 {
		fmt.Println("No install destinations selected.")
	}
	return nil
}

// installInstructionBlocks applies (or with dryRun prints) the instruction
// block edits consent allows. --repo-only never touches the global files.
func installInstructionBlocks(args Args, consent manageInstructions, dryRun bool) error {
	changes, err := planInstallInstructionBlocks(args, consent)
	if err != nil {
		return err
	}
	changed, err := applyInstructionBlocks(changes, dryRun, args.Bool("json"))
	if err != nil {
		return err
	}
	if args.Bool("json") {
		emitJSON(map[string]any{"ok": true, "dry_run": dryRun, "manage_instructions": string(consent), "instruction_blocks": changed})
	} else if len(changed) == 0 {
		fmt.Printf("No Tusker instruction blocks would change (%s: %s).\n", manageInstructionsKey, consent)
	}
	return nil
}

func installInstructionBlocksQuiet(args Args, consent manageInstructions) ([]managedBlockChange, error) {
	changes, err := planInstallInstructionBlocks(args, consent)
	if err != nil {
		return nil, err
	}
	return applyInstructionBlocks(changes, false, true)
}

func planInstallInstructionBlocks(args Args, consent manageInstructions) ([]managedBlockChange, error) {
	if args.Bool("repo-only") {
		consent = manageInstructions(strings.NewReplacer("both", "repo", "global", manageInstructionsNone).Replace(string(consent)))
	}
	repoRoot := ""
	if repoPath := strings.TrimSpace(args.String("repo")); repoPath != "" {
		abs, err := filepath.Abs(repoPath)
		if err != nil {
			return nil, err
		}
		repoRoot = abs
	} else if root, err := findRepoRoot(mustGetwd()); err == nil {
		repoRoot = root
	}
	return planInstructionBlocks(consent, repoRoot)
}

func printUserSkillRefreshGuidance(command string, destinations []string) {
	if len(destinations) == 0 {
		fmt.Println("No existing Tusker user skill installs found.")
	} else {
		fmt.Println("Existing Tusker user skill installs (not refreshed):")
		for _, destination := range destinations {
			fmt.Printf("  %s\n", destination)
		}
	}
	fmt.Printf("Refresh them explicitly with: tusker %s --all-user-skills\n", command)
}

func uniqueInstallDestinations(values []string) []string {
	var out []string
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || containsString(out, value) {
			continue
		}
		out = append(out, value)
	}
	return out
}

func defaultCodexUserSkillDestination() string {
	return filepath.Join(userHomeDir(), ".agents", "skills", currentSkillInstallDir)
}

func existingUserSkillDestinations() []string {
	candidates := []string{
		defaultCodexUserSkillDestination(),
		filepath.Join(userHomeDir(), ".codex", "skills", currentSkillInstallDir),
		filepath.Join(userHomeDir(), ".claude", "skills", currentSkillInstallDir),
	}
	var destinations []string
	for _, candidate := range candidates {
		if fileExists(candidate) {
			destinations = append(destinations, candidate)
		}
	}
	return destinations
}

func installSkillPayloadWithMode(destination, mode string) error {
	return installSkillPayloadWithModeFrom(destination, mode, "")
}

func installSkillPayloadWithModeFrom(destination, mode, sourceArg string) error {
	switch mode {
	case skillInstallModeCopy:
		return installSkillPayloadCopyFrom(destination, sourceArg)
	case skillInstallModeLink:
		return installSkillPayloadSymlink(destination, sourceArg)
	default:
		return tuskerError(errorInvalidArg, "invalid skill install mode: "+mode, withHint("Use --skill-mode copy or --skill-mode symlink."))
	}
}

func installSkillPayloadCopyFrom(destination, sourceArg string) error {
	entries, contract, sourceKind, sourceIdentity, err := skillCopySource(sourceArg)
	if err != nil {
		return err
	}
	return replaceSkillInstallDestination(destination, func(stage string) error {
		for _, entry := range entries {
			target := filepath.Join(stage, filepath.FromSlash(entry.Relative))
			if err := writeText(target, entry.Content); err != nil {
				return err
			}
		}
		return writeSkillMaterializationProvenanceWithContract(stage, sourceKind, sourceIdentity, contract)
	})
}

func skillCopySource(sourceArg string) ([]skillbundle.PayloadEntry, authoringContractProvenance, string, string, error) {
	if strings.TrimSpace(sourceArg) == "" {
		entries, err := skillbundle.PayloadEntries()
		if err != nil {
			return nil, authoringContractProvenance{}, "", "", err
		}
		contract, err := embeddedAuthoringContractProvenance()
		return entries, contract, "embedded", portableSkillSourceIdentity("embedded"), err
	}
	source, err := canonicalSkillSourceDir(sourceArg)
	if err != nil {
		return nil, authoringContractProvenance{}, "", "", err
	}
	if err := validateCurrentCanonicalTuskerSkillPackage(source); err != nil {
		return nil, authoringContractProvenance{}, "", "", err
	}
	contract, err := authoringContractProvenanceFromPackage(source)
	if err != nil {
		return nil, authoringContractProvenance{}, "", "", err
	}
	entries := []skillbundle.PayloadEntry{}
	err = filepath.WalkDir(source, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("canonical skill source contains symlinked file: %s", path)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("canonical skill source contains special file: %s", path)
		}
		rel, err := filepath.Rel(source, path)
		if err != nil || rel == "." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.Base(rel) == skillProvenanceFilename {
			return fmt.Errorf("canonical skill source contains invalid package path: %s", path)
		}
		for _, forbidden := range []string{"work", "epics", "evidence", "attempts", "events", "_generated", "_system", "dashboards", "Attachments"} {
			if strings.HasPrefix(filepath.ToSlash(rel), forbidden+"/") {
				return fmt.Errorf("canonical skill source contains forbidden package path: %s", rel)
			}
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		entries = append(entries, skillbundle.PayloadEntry{Relative: filepath.ToSlash(rel), Content: string(raw)})
		return nil
	})
	if err != nil {
		return nil, authoringContractProvenance{}, "", "", err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Relative < entries[j].Relative })
	return entries, contract, "canonical", portableSkillSourceIdentity("canonical"), nil
}

func installSkillPayloadSymlink(destination, sourceArg string) error {
	source, err := canonicalSkillSourceDir(sourceArg)
	if err != nil {
		return err
	}
	if err := validateCurrentCanonicalTuskerSkillPackage(source); err != nil {
		return err
	}
	return replaceSkillInstallDestination(destination, func(stage string) error {
		return os.Symlink(skillSymlinkTarget(source, destination), stage)
	})
}

// skillSymlinkTarget keeps repo-local skill installs portable. An absolute
// target only resolves inside the checkout that wrote it, so the generated
// install looks canonical in one working copy and points at a foreign tree in
// every git worktree and fresh clone. A relative target travels with the tree.
// Installs outside the source repo — user-home destinations — keep the absolute
// target, because a relative path between two unrelated trees is meaningless.
func skillSymlinkTarget(source, destination string) string {
	absDestination, err := filepath.Abs(destination)
	if err != nil {
		return source
	}
	repoRoot, err := findRepoRoot(source)
	if err != nil || repoRoot == "" || !isRepoLocalSkillDestination(absDestination, repoRoot) {
		return source
	}
	relative, err := filepath.Rel(filepath.Dir(absDestination), source)
	if err != nil || relative == "" {
		return source
	}
	return relative
}

func canonicalSkillSourceDir(sourceArg string) (string, error) {
	if sourceArg = firstNonEmpty(strings.TrimSpace(sourceArg), strings.TrimSpace(os.Getenv("TUSKER_SKILL_SOURCE"))); sourceArg != "" {
		source, err := filepath.Abs(sourceArg)
		if err != nil {
			return "", err
		}
		if fileExists(filepath.Join(source, "SKILL.md")) {
			if resolved, resolveErr := filepath.EvalSymlinks(source); resolveErr == nil {
				source = resolved
			}
			return source, nil
		}
		for _, nested := range []string{filepath.Join(source, "skills", "tusker"), filepath.Join(source, "skill")} {
			if fileExists(filepath.Join(nested, "SKILL.md")) {
				return nested, nil
			}
		}
		return "", tuskerError(errorNotFound, "canonical Tusker skill source is missing: "+source, withHint("pass --source <tusker-checkout> or --source <tusker-checkout>/skills/tusker"))
	}
	repoRoot, err := findRepoRoot(mustGetwd())
	if err != nil {
		return "", err
	}
	if repoRoot == "" {
		return "", tuskerError(errorNotFound, "cannot symlink Tusker skill without a source checkout", withHint("Use --source <tusker-checkout>, set TUSKER_SKILL_SOURCE, or use --skill-mode copy for portable installs from a release binary."))
	}
	source := filepath.Join(repoRoot, "skills", "tusker")
	if !fileExists(filepath.Join(source, "SKILL.md")) {
		return "", tuskerError(errorNotFound, "canonical Tusker skill source is missing: "+source)
	}
	return source, nil
}

func skillInstallModeForDestination(args Args, destination, repoRoot string) (string, error) {
	// A repo that commits its skills as real files keeps them that way: the
	// install refreshes the copy and never swaps it for a symlink, which would
	// show up as a deletion of every tracked file.
	if repoRoot != "" && isRepoLocalSkillDestination(destination, repoRoot) && repoTracksSkillCopy(repoRoot, destination) {
		return skillInstallModeCopy, nil
	}
	if mode := strings.TrimSpace(firstNonEmpty(args.String("skill-mode"), args.String("mode"))); mode != "" {
		return normalizeSkillInstallMode(mode)
	}
	if repoRoot != "" && isRepoLocalSkillDestination(destination, repoRoot) {
		return skillInstallModeLink, nil
	}
	return skillInstallModeCopy, nil
}

// repoTracksSkillCopy reports a skill folder committed as regular files
// (not as one symlink entry).
func repoTracksSkillCopy(repoRoot, destination string) bool {
	rel, err := filepath.Rel(repoRoot, destination)
	if err != nil || strings.HasPrefix(rel, "..") {
		return false
	}
	out, err := exec.Command("git", "-C", repoRoot, "ls-files", "-s", "--", filepath.ToSlash(rel)).Output()
	if err != nil {
		return false
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if strings.HasPrefix(line, "100") {
			return true
		}
	}
	return false
}

func normalizeSkillInstallMode(mode string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", skillInstallModeCopy:
		return skillInstallModeCopy, nil
	case skillInstallModeLink, "link":
		return skillInstallModeLink, nil
	default:
		return "", tuskerError(errorInvalidArg, "invalid skill install mode: "+mode, withHint("Use copy or symlink."))
	}
}

func isRepoLocalSkillDestination(destination, repoRoot string) bool {
	if repoRoot == "" {
		return false
	}
	absDestination, err := filepath.Abs(destination)
	if err != nil {
		return false
	}
	absRepo, err := filepath.Abs(repoRoot)
	if err != nil {
		return false
	}
	for _, rel := range []string{
		filepath.Join(".agents", "skills", currentSkillInstallDir),
		filepath.Join(".claude", "skills", currentSkillInstallDir),
	} {
		if absDestination == filepath.Join(absRepo, rel) {
			return true
		}
	}
	return false
}

func skillBundleCmd(args Args) error {
	if args.Bool("help") {
		printSkillBundleHelp()
		return nil
	}
	repo := strings.TrimSpace(args.String("repo"))
	if repo == "" {
		repo = "."
	}
	repoRoot, err := filepath.Abs(repo)
	if err != nil {
		return err
	}
	out := strings.TrimSpace(args.String("out"))
	explicitOut := out != ""
	if out == "" {
		out = filepath.Join(repoRoot, ".tusker", "_generated", "skill-bundle")
	} else if !filepath.IsAbs(out) {
		out = filepath.Join(repoRoot, out)
	}
	out, err = filepath.Abs(out)
	if err != nil {
		return err
	}
	boundary, err := bundleOutputBoundary(repoRoot, out)
	if err != nil {
		return err
	}
	if info, statErr := os.Lstat(out); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return tuskerError(errorInvalidArg, "bundle output must be a managed directory, not a symlink or file: "+out)
		}
		defaultOut := filepath.Join(repoRoot, ".tusker", "_generated", "skill-bundle")
		if explicitOut && !sameCleanPath(out, defaultOut) && !fileExists(filepath.Join(out, skillBundleMarker)) {
			return tuskerError(errorInvalidArg, "refusing to replace an arbitrary existing bundle output directory: "+out, withHint("choose a new --out path or an existing Tusker bundle containing "+skillBundleMarker))
		}
	} else if !os.IsNotExist(statErr) {
		return statErr
	}
	destinations := []string{
		filepath.Join(out, ".agents", "skills", currentSkillInstallDir),
		filepath.Join(out, ".claude", "skills", currentSkillInstallDir),
	}
	if err := replaceOwnedFilesystemEntry(out, boundary, false, func(stage string) error {
		if err := os.Mkdir(stage, 0o755); err != nil {
			return err
		}
		for _, rel := range []string{
			filepath.Join(".agents", "skills", currentSkillInstallDir),
			filepath.Join(".claude", "skills", currentSkillInstallDir),
		} {
			if err := installSkillPayloadWithMode(filepath.Join(stage, rel), skillInstallModeCopy); err != nil {
				return err
			}
			if _, err := installCompanionSkills(filepath.Join(stage, rel), skillInstallModeCopy, "", ""); err != nil {
				return err
			}
		}
		return writeText(filepath.Join(stage, skillBundleMarker), "schema: tusker.skill-bundle/v1\n")
	}); err != nil {
		return err
	}
	if args.Bool("json") {
		emitJSON(map[string]any{
			"ok":            true,
			"mode":          skillInstallModeCopy,
			"out":           out,
			"installed":     destinations,
			"dereferenced":  true,
			"source_policy": "canonical skill source; generated bundle is not editable source",
		})
		return nil
	}
	fmt.Printf("Bundled materialized Tusker skills at %s\n", out)
	for _, destination := range destinations {
		fmt.Printf("Installed Tusker skill at %s (copy)\n", destination)
	}
	return nil
}

func installBinarySymlink(args Args) error {
	binarySource, err := ensureInstallBinarySource()
	if err != nil {
		return err
	}
	return installBinarySymlinkFrom(args, binarySource)
}

func preflightInstallBinary(args Args) error {
	binarySource, err := ensureInstallBinarySource()
	if err != nil {
		return err
	}
	_, err = binaryInstallPlanForSource(args, binarySource)
	return err
}

func installBinarySymlinkFrom(args Args, binarySource string) error {
	return installBinarySymlinkFromWithRename(args, binarySource, os.Rename)
}

func installBinarySymlinkFromWithRename(args Args, binarySource string, rename func(string, string) error) error {
	plan, err := binaryInstallPlanForSource(args, binarySource)
	if err != nil {
		return err
	}
	if err := ensureDir(filepath.Dir(plan.target)); err != nil {
		return err
	}
	if err := replaceBinarySymlinkAtomically(plan.source, plan.target, rename); err != nil {
		return err
	}
	fmt.Printf("Symlinked %s -> %s\n", plan.target, plan.source)

	pathParts := strings.Split(os.Getenv("PATH"), string(os.PathListSeparator))
	if !containsString(pathParts, filepath.Dir(plan.target)) {
		fmt.Printf("Note: %s is not on your PATH. Add it to your shell rc to call `tusker` directly.\n", filepath.Dir(plan.target))
	}
	return nil
}

type binaryInstallPlan struct {
	source string
	target string
}

func binaryInstallPlanForSource(args Args, binarySource string) (binaryInstallPlan, error) {
	binDir := args.String("bin-dir")
	if binDir == "" {
		binDir = pickBinDir()
	}
	if binDir == "" {
		return binaryInstallPlan{}, tuskerError(errorInvalidArg, "No writable bin dir found on PATH. Pass --bin --bin-dir <path> (e.g. ~/.local/bin), or --no-bin to skip.")
	}
	binDir, err := filepath.Abs(binDir)
	if err != nil {
		return binaryInstallPlan{}, err
	}
	binarySource, err = filepath.Abs(binarySource)
	if err != nil {
		return binaryInstallPlan{}, err
	}
	if evaluated, evalErr := filepath.EvalSymlinks(binarySource); evalErr != nil {
		return binaryInstallPlan{}, fmt.Errorf("resolve binary install source %s: %w", binarySource, evalErr)
	} else {
		binarySource = evaluated
	}
	target := filepath.Join(binDir, "tusker")
	same, err := binaryInstallSourceMatchesTarget(binarySource, target)
	if err != nil {
		return binaryInstallPlan{}, err
	}
	if same {
		return binaryInstallPlan{}, tuskerError(
			errorInvalidArg,
			fmt.Sprintf("refusing to update %s: the binary source and destination are the same file; release-installed Tusker binaries must be updated by rerunning the release installer", target),
			withHint("Run `curl -fsSL https://raw.githubusercontent.com/srv1n/tusker/main/scripts/install.sh | sh` to install the latest release, or use `tusker update --no-bin`; add --all-user-skills when refreshing user skills."),
		)
	}
	return binaryInstallPlan{source: binarySource, target: target}, nil
}

func binaryInstallSourceMatchesTarget(binarySource, target string) (bool, error) {
	targetEndpoint, err := canonicalInstallEndpoint(target)
	if err != nil {
		return false, err
	}
	if filepath.Clean(binarySource) == targetEndpoint {
		return true, nil
	}

	sourceInfo, err := os.Stat(binarySource)
	if err != nil {
		return false, err
	}
	targetInfo, err := os.Lstat(target)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if targetInfo.Mode()&os.ModeSymlink != 0 {
		return false, nil
	}
	return os.SameFile(sourceInfo, targetInfo), nil
}

func canonicalInstallEndpoint(path string) (string, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	parent := filepath.Dir(absPath)
	evaluatedParent, err := filepath.EvalSymlinks(parent)
	if err == nil {
		parent = evaluatedParent
	} else if !os.IsNotExist(err) {
		return "", err
	}
	return filepath.Clean(filepath.Join(parent, filepath.Base(absPath))), nil
}

func replaceBinarySymlinkAtomically(binarySource, target string, rename func(string, string) error) error {
	stageDir, err := os.MkdirTemp(filepath.Dir(target), ".tusker-install-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stageDir)

	staged := filepath.Join(stageDir, filepath.Base(target))
	if err := os.Symlink(binarySource, staged); err != nil {
		return err
	}
	if err := rename(staged, target); err != nil {
		return fmt.Errorf("atomically replace %s: %w", target, err)
	}
	return nil
}

func ensureInstallBinarySource() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	evaluated, evalErr := filepath.EvalSymlinks(executable)
	if evalErr == nil {
		executable = evaluated
	}
	repoRoot, err := findRepoRoot(mustGetwd())
	if err != nil {
		return "", err
	}
	if repoRoot != "" {
		relativeToRepo, relErr := filepath.Rel(repoRoot, executable)
		if relErr == nil && relativeToRepo != "." && !strings.HasPrefix(relativeToRepo, "..") && !looksLikeGoBuildCache(executable) {
			return executable, nil
		}

		binaryPath := filepath.Join(repoRoot, "dist", "tusker")
		if err := ensureDir(filepath.Dir(binaryPath)); err != nil {
			return "", err
		}
		cmd := exec.Command("go", "build", "-o", binaryPath, "./cmd/tusker")
		cmd.Dir = repoRoot
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return "", tuskerError(errorInvalidArg, "Failed to build dist/tusker. Run `go build -o dist/tusker ./cmd/tusker` manually and retry.")
		}
		stripMacOSBuildProvenance(binaryPath)
		return binaryPath, nil
	}

	if executable != "" && !looksLikeGoBuildCache(executable) && !strings.HasPrefix(executable, os.TempDir()+string(filepath.Separator)) {
		return executable, nil
	}

	return "", tuskerError(errorNotFound, "Could not find repo root to build dist/tusker for installation.")
}

func pickBinDir() string {
	candidates := []string{
		filepath.Join(userHomeDir(), ".local", "bin"),
		"/opt/homebrew/bin",
		"/usr/local/bin",
	}
	pathParts := strings.Split(os.Getenv("PATH"), string(os.PathListSeparator))
	for _, candidate := range candidates {
		if !containsString(pathParts, candidate) {
			continue
		}
		if unixWritable(candidate) {
			return candidate
		}
	}
	return filepath.Join(userHomeDir(), ".local", "bin")
}

func findRepoRoot(start string) (string, error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	for {
		if fileExists(filepath.Join(dir, "go.mod")) && (fileExists(filepath.Join(dir, "skills", "tusker", "SKILL.md")) || fileExists(filepath.Join(dir, "skill", "SKILL.md"))) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", nil
		}
		dir = parent
	}
}

func printUpdateHelp() {
	fmt.Println(`Usage:
  tusker install [--bin-dir <path>] [--bin] [--no-bin] [--all-user-skills] [--codex-user] [--claude-user] [--repo <path>] [--repo-only] [--skills-only] [--mode copy|symlink] [--source <checkout>] [--json]
  tusker install [--manage-instructions global|repo|both|none] [--dry-run] [--json]

Purpose:
  Refresh selected skill installs from the currently running binary. Use --bin
  when the PATH symlink should also be updated after pulling, rebuilding, or
  replacing the Tusker binary.

Behavior:
  - refreshes existing user skills in ~/.agents, ~/.codex, and ~/.claude only
    with --all-user-skills (or the compatibility alias --refresh-existing-user-skills)
  - relinks tusker on PATH only with --bin; --no-bin remains accepted as a no-op
  - with --repo, refreshes the repo-local .agents skill install and the
    generated .claude compatibility install for Claude Code; repo-local
    installs default to symlink mode, while user installs default to copy mode
    and refreshes the managed AGENTS.md/CLAUDE.md Tusker bootstrap block
    with compact proof/context guidance
  - --source points symlink mode at a canonical Tusker checkout or skill dir
  - with --repo-only, skips user skill installs and touches only the repo
  - with --skills-only, regenerates only the repo .agents/.claude skill
    packages and leaves AGENTS.md/CLAUDE.md untouched (the old skill sync)
  - --mode (alias --skill-mode) picks copy or symlink for every destination
  - companion skills (tusker-docs-consolidate) install beside every tusker
    skill destination; a live symlink already there is kept
  - manage_instructions in ~/.config/tusker/config.yaml (set by
    --manage-instructions, or asked once on a TTY; default none) lets install
    keep the generated block between <!-- tusker:global:begin/end --> current
    in ~/.claude/CLAUDE.md, ~/.codex/AGENTS.md and ~/.gemini/GEMINI.md
    (symlinks resolved, each real file written once) and refresh an existing
    Tusker block in the repo's AGENTS.md/CLAUDE.md; init adds the repo block.
    Text outside the markers is never touched; every changed file is printed
  - --dry-run prints the instruction block diffs and changes nothing

Examples:
  tusker install
  tusker install --bin --bin-dir ~/.local/bin
  tusker install --all-user-skills
  tusker install --manage-instructions both --dry-run
  tusker install --repo . --repo-only
  tusker install --repo . --repo-only --mode copy
  tusker install --repo . --repo-only --mode symlink --source ~/src/tusker
  tusker install --repo . --repo-only --skills-only --mode copy`)
}

func printSkillBundleHelp() {
	fmt.Println(`Usage:
  tusker skill bundle [--repo <path>] [--out <path>] [--dereference-symlinks] [--json]

Purpose:
  Create a portable materialized skill bundle for handoff packets, cloud
  runners, or machines that cannot follow local symlinks. Generated bundle
  copies are not editable source.

Examples:
  tusker skill bundle --repo .
  tusker skill bundle --repo . --out .tusker/_generated/skill-bundle`)
}

func initCmd(args Args) error {
	if args.Bool("help") {
		printInitHelp()
		return nil
	}
	cwd := mustGetwd()
	yes := args.Bool("yes")
	vaultPath := filepath.Join(cwd, defaultRepoVaultDir)
	explicitVault := args.String("vault") != ""
	if explicit := args.String("vault"); explicit != "" {
		vaultPath, _ = filepath.Abs(explicit)
	}
	if project, ok, discoveryErr := discoverRegisteredProjectVault(cwd); discoveryErr != nil {
		if !args.Bool("isolated-vault") {
			return discoveryErr
		}
	} else if ok {
		if args.Bool("use-project-vault") {
			vaultPath = project.VaultRoot
			explicitVault = true
		} else if !sameCanonicalProjectPath(vaultPath, project.VaultRoot) && !args.Bool("isolated-vault") {
			return duplicateProjectVaultInitError(cwd, vaultPath, project)
		}
	}
	var err error
	var preservedSpecs *tuskerSpecSnapshot
	if args.Bool("purge-state") && args.Bool("preserve-specs") {
		preservedSpecs, err = snapshotTuskerSpecs(cwd)
		if err != nil {
			return err
		}
		if preservedSpecs != nil {
			defer func() {
				if preservedSpecs != nil {
					_ = preservedSpecs.restore(cwd)
					preservedSpecs.cleanup()
				}
			}()
		}
	}
	if args.Bool("purge-state") {
		purgeArgs := Args{"repo": cwd, "only-tusker-state": "true", "yes": "true"}
		if args.Bool("quiet") {
			purgeArgs["quiet"] = "true"
		}
		if err := tuskerPurgeCmd(purgeArgs); err != nil {
			return err
		}
	}
	_, mountArgPresent := args["mount"]
	_, withMountArgPresent := args["with-mount"]
	noMount := args.Bool("no-mount")
	mountTracker := (args.Bool("mount") || args.Bool("with-mount")) && !noMount
	fresh := args.Bool("fresh")
	vaultOnly := args.Bool("vault-only")
	interactive := !yes && isTTY(os.Stdin)
	reader := bufio.NewReader(os.Stdin)
	ask := func(question string, defaultYes bool) (bool, error) {
		if yes {
			return defaultYes, nil
		}
		if !interactive {
			return false, tuskerError(errorInvalidArg, question+" - stdin is not a TTY; pass --yes to accept all defaults")
		}
		suffix := "[Y/n]"
		if !defaultYes {
			suffix = "[y/N]"
		}
		fmt.Printf("%s %s ", question, suffix)
		answer, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return false, err
		}
		answer = strings.TrimSpace(strings.ToLower(answer))
		if answer == "" {
			return defaultYes, nil
		}
		return answer == "y" || answer == "yes", nil
	}
	initWrites := []string{}
	recordWrite := func(path, undo string) {
		displayed := initPathForDisplay(cwd, path)
		fmt.Printf("wrote %s — undo: %s\n", displayed, undo)
		initWrites = append(initWrites, displayed)
	}
	if fresh && fileExists(vaultPath) {
		backupPath := vaultPath + ".backup-" + time.Now().UTC().Format("20060102-150405")
		doBackup, err := ask(fmt.Sprintf("Move existing %s to %s and recreate it cleanly?", vaultPath, backupPath), true)
		if err != nil {
			return err
		}
		if doBackup {
			if err := os.Rename(vaultPath, backupPath); err != nil {
				return err
			}
			fmt.Printf("Moved existing vault to %s\n", backupPath)
		}
	}
	existingVault := ""
	if isVaultDir(vaultPath) {
		existingVault = vaultPath
	} else if !explicitVault && !mountTracker && !args.Bool("isolated-vault") {
		discovered, _ := discoverVault(cwd)
		if discovered != "" {
			existingVault = discovered
		}
	}
	domainIndex := v7PortableDomainAbs(v7RepoRoot(firstNonEmpty(existingVault, vaultPath)), "project")
	domainIndexExisted := fileExists(domainIndex)
	if existingVault != "" {
		fmt.Printf("Vault already present at %s\n", existingVault)
	} else {
		doVault, err := ask(fmt.Sprintf("Create vault at %s?", vaultPath), true)
		if err != nil {
			return err
		}
		if doVault {
			if err := bootstrapV7Profile(vaultPath, ""); err != nil {
				return err
			}
			fmt.Printf("Initialized vault at %s\n", vaultPath)
		} else {
			fmt.Println("Skipped vault initialization. Aborting - init needs a vault.")
			return nil
		}
	}
	effectiveVault := existingVault
	if effectiveVault == "" {
		effectiveVault = vaultPath
	}
	if err := bootstrapV7Profile(effectiveVault, ""); err != nil {
		return err
	}
	if !domainIndexExisted && fileExists(domainIndex) {
		recordWrite(domainIndex, "remove the generated documentation and repo-local skill directories manually")
	}
	writes, err := scaffoldDocumentationSystem(v7RepoRoot(effectiveVault))
	if err != nil {
		return err
	}
	for _, write := range writes {
		recordWrite(write.path, write.undo)
	}
	if err := workflowInitCmd(Args{"vault": effectiveVault, "quiet": "true"}); err != nil {
		return err
	}
	if preservedSpecs != nil {
		if err := preservedSpecs.restore(cwd); err != nil {
			return err
		}
		preservedSpecs.cleanup()
		preservedSpecs = nil
	}
	purgeUndo := fmt.Sprintf("remove the generated Tusker vault manually at %s", effectiveVault)
	if sameCanonicalProjectPath(effectiveVault, filepath.Join(cwd, defaultRepoVaultDir)) {
		purgeUndo = "tusker reset --no-init --repo . --only-tusker-state --yes"
	}
	recordWrite(effectiveVault, purgeUndo)
	vaultRelative := relativeFromRepo(cwd, effectiveVault)
	if vaultRelative == "" {
		vaultRelative = defaultRepoVaultDir
	}
	if !vaultOnly && !args.Bool("no-pointers") {
		consent, _, err := storedManageInstructions()
		if err != nil {
			return err
		}
		readmeLink := filepath.ToSlash(filepath.Join(vaultRelative, "README.md"))
		for _, filename := range []string{"AGENTS.md", "CLAUDE.md"} {
			filePath := filepath.Join(cwd, filename)
			question := fmt.Sprintf("%s doesn't exist - create it with the tusker pointer?", filename)
			if fileExists(filePath) {
				question = fmt.Sprintf("Found %s - inject tusker epic-roster pointer?", filename)
			}
			doInject := args.Bool("with-pointers") || consent.repo()
			if !doInject {
				var err error
				doInject, err = ask(question, false)
				if err != nil {
					return err
				}
			}
			if !doInject {
				continue
			}
			changed, err := upsertTuskerPointer(filePath, readmeLink)
			if err != nil {
				return err
			}
			if changed != "" {
				fmt.Printf("%s %s\n", capitalize(changed), filePath)
				recordWrite(filename+" pointer block", purgeUndo)
			}
		}
	}
	if !vaultOnly && !args.Bool("no-contract") {
		doContract := args.Bool("with-contract")
		if !doContract {
			var err error
			doContract, err = ask("Install repo-contract files (.github templates, agent-workflow docs)?", false)
			if err != nil {
				return err
			}
		}
		if doContract {
			contractArgs := Args{"repo": cwd, "vault": effectiveVault, "skip-pointers": "true"}
			if args.Bool("force") {
				contractArgs["force"] = "true" // overwrite existing contract files
			}
			report, err := syncRepoContractWithReport(contractArgs)
			if err != nil {
				return err
			}
			for _, line := range report {
				for _, prefix := range []string{"Copied ", "Updated ", "Created "} {
					if strings.HasPrefix(line, prefix) {
						recordWrite(strings.TrimPrefix(line, prefix), "remove the generated repo-contract file manually")
						break
					}
				}
			}
		}
	}
	if err := reindex(Args{"vault": effectiveVault, "quiet": "true"}); err != nil {
		return err
	}
	recordWrite(filepath.Join(effectiveVault, "_generated"), purgeUndo)
	if !mountTracker && !mountArgPresent && !withMountArgPresent && !noMount && configuredWorkspaceVaultPath() != "" {
		doMount, err := ask("Mount this repo tracker in your configured Obsidian vault?", false)
		if err != nil {
			return err
		}
		mountTracker = doMount
	}
	if mountTracker {
		mountArgs := Args{"repo": cwd, "vault": effectiveVault, "quiet": "true"}
		if name := strings.TrimSpace(args.String("mount-name")); name != "" {
			mountArgs["name"] = name
		}
		if err := vaultMountCmd(mountArgs); err != nil {
			return err
		}
		mountRoot := configuredWorkspaceVaultPath()
		mountName := strings.TrimSpace(args.String("mount-name"))
		if mountName == "" {
			mountName = defaultMountName(cwd)
		}
		recordWrite(filepath.Join(mountRoot, sanitizeMountName(mountName)), "tusker vault --unmount --repo .")
	}
	fmt.Println()
	fmt.Println("Summary of writes:")
	for _, path := range initWrites {
		fmt.Printf("  %s\n", path)
	}
	fmt.Println()
	fmt.Println("Done. Next steps:")
	fmt.Println("  tusker check --only validate --vault " + effectiveVault)
	fmt.Println("  tusker domain list --vault " + effectiveVault)
	fmt.Println("  tusker publish skill --vault " + effectiveVault)
	return nil
}

func initPathForDisplay(repoRoot, path string) string {
	rel, err := filepath.Rel(repoRoot, path)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(rel)
	}
	return path
}

const tuskerGitignoreBlock = "# tusker\nconfig.local.yaml\n_system/generated/\n.obsidian/workspace*\n.obsidian/cache\n.trash/\nevents/**/*.json\nattempts/**/*.json\nattempts/**/*.jsonl\nattempts/**/*.log\n_generated/\nscratch/\nverify/\ntidy/\nworkspaces/\n_runtime/\n_system/locks/\nevidence/**/artifacts/\n"

func missingTuskerGitignoreLines(current string) []string {
	present := map[string]bool{}
	for _, line := range strings.Split(current, "\n") {
		present[line] = true
	}
	var missing []string
	for _, line := range strings.Split(strings.TrimSuffix(tuskerGitignoreBlock, "\n"), "\n") {
		if !present[line] {
			missing = append(missing, line)
		}
	}
	return missing
}

func upsertGitignore(vaultPath string) error {
	filePath := filepath.Join(vaultPath, ".gitignore")
	current, err := readText(filePath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	missing := missingTuskerGitignoreLines(current)
	if len(missing) == 0 {
		return nil
	}
	if current != "" && !strings.HasSuffix(current, "\n") {
		current += "\n"
	}
	return writeText(filePath, current+strings.Join(missing, "\n")+"\n")
}

// repoHasDocsTree reports a repo with a docs/system knowledge tree; the
// managed block names its map and `tusker docs find` only then.
func repoHasDocsTree(repoRoot string) bool {
	return repoRoot != "" && dirExists(filepath.Join(repoRoot, "docs", "system"))
}

func renderTuskerPointerBlock(readmeLink string, docsTree bool) string {
	vaultRoot := tuskerVaultRootFromReadme(readmeLink)
	docs := []string{
		"Before answering how or why, run `tusker docs find <2-4 keywords>` and read the hit before grepping code.",
		"",
		"Use the `tusker` skill for tracked work. Project knowledge lives in `docs/system/`: map `docs/system/INDEX.md`, search `tusker docs find <terms>` (a weak hit prints the docs tree).",
	}
	if !docsTree {
		docs = []string{
			"Use the `tusker` skill for tracked work. This repo has no `docs/system/` knowledge tree yet: start one with the `tusker-docs-consolidate` skill (it creates the tree and moves existing docs into it); `tusker new doc` then adds to it.",
		}
	}
	return strings.Join(append(append([]string{
		tuskerPointerBegin,
		"## Tusker",
		"",
	}, docs...), []string{
		"",
		"- Pick work with `tusker list --next`; read the whole ticket with `tusker show <TASK-ID>`, never through `head` or `tail`: its header counts the rows and checks, and it ends with `end of ticket` or a `+N lines` footer (neither means it was cut; rerun it).",
		"- Run `tusker start <TASK-ID> --by agent:<you>` when you begin (status views show it as running). Implement it yourself and commit, then run `tusker done <TASK-ID> --by agent:<you>`. Run the checks yourself first; `done` reruns nothing, records them as passing at your HEAD, lists every acceptance row with its proof (an UNPROVEN row is not done) and closes the task (or sends it to review when a requirement has no proof). Never launch a daemon or a nested worker.",
		"- Handing a task to a subagent: pass the task ID and have it run `tusker show <TASK-ID>` itself and read all of it; never paraphrase the ticket. A report is not the ticket: compare it with the rows `tusker show` prints before you accept the work.",
		"- A person is needed only for credentials, OAuth or account access, payment, or a destructive external action: add a gate with `tusker new gate --blocks <TASK-ID>` and continue other work.",
		fmt.Sprintf("- Do not read `%s/events`, `_generated`, `attempts`, `evidence`, `Attachments`, raw logs, or full task files unless the task requires it.", vaultRoot),
		fmt.Sprintf("- Put noisy logs in `%s/scratch/<TASK-ID>/`; `tusker gc` reclaims a task's scratch %d days after it closes.", vaultRoot, defaultScratchTTLDays),
		feedbackPointerInstruction(),
		tuskerPointerEnd,
	}...), "\n")
}

func tuskerVaultRootFromReadme(readmeLink string) string {
	readmeLink = strings.TrimSpace(filepath.ToSlash(readmeLink))
	if readmeLink == "" {
		return defaultRepoVaultDir
	}
	dir := filepath.ToSlash(filepath.Dir(readmeLink))
	if dir == "." || dir == "" {
		return "."
	}
	return dir
}

func upsertRepoTuskerPointers(repoPath, vaultArg string) ([]repoPointerUpdate, error) {
	vaultPath, err := repoTuskerVaultPath(repoPath, vaultArg)
	if err != nil {
		return nil, err
	}
	readmeLink := repoTuskerReadmeLink(repoPath, vaultPath)
	var updates []repoPointerUpdate
	for _, filename := range []string{"AGENTS.md", "CLAUDE.md"} {
		filePath := filepath.Join(repoPath, filename)
		changed, err := upsertTuskerPointer(filePath, readmeLink)
		if err != nil {
			return nil, err
		}
		if changed != "" {
			updates = append(updates, repoPointerUpdate{path: filePath, action: changed})
		}
	}
	return updates, nil
}

func repoTuskerReadmeLink(repoPath, vaultPath string) string {
	vaultRelative := defaultRepoVaultDir
	if vaultPath != "" {
		vaultRelative = relativeFromRepo(repoPath, vaultPath)
	}
	readmeLink := "README.md"
	if vaultRelative != "" {
		readmeLink = filepath.ToSlash(filepath.Join(vaultRelative, "README.md"))
	}
	return readmeLink
}

func repoTuskerVaultPath(repoPath, vaultArg string) (string, error) {
	if strings.TrimSpace(vaultArg) != "" {
		return filepath.Abs(vaultArg)
	}
	if discovered, _ := discoverVault(repoPath); discovered != "" {
		return discovered, nil
	}
	return filepath.Join(repoPath, defaultRepoVaultDir), nil
}

func repoPointerUpdatePaths(updates []repoPointerUpdate) []string {
	paths := make([]string, 0, len(updates))
	for _, update := range updates {
		paths = append(paths, update.path)
	}
	return paths
}

func repoAgentGuidanceFlatteningWarning(repoPath, vaultArg string, updates []repoPointerUpdate) string {
	if len(updates) == 0 {
		return ""
	}
	vaultPath, err := repoTuskerVaultPath(repoPath, vaultArg)
	if err != nil || fileExists(filepath.Join(vaultPath, "SKILL.md")) {
		return ""
	}
	audit, err := auditV7AgentGuidance(repoPath, vaultPath)
	if err != nil || len(audit.Findings) == 0 {
		return ""
	}
	return fmt.Sprintf("non-managed AGENTS/CLAUDE guidance exists but %s is missing; run `tusker check --only skills --repo %s --write` before flattening root guidance", filepath.ToSlash(filepath.Join(relativeFromRepo(repoPath, vaultPath), "SKILL.md")), repoPath)
}

func upsertTuskerPointer(filePath, readmeLink string) (string, error) {
	if importsAgentsFile(filePath) {
		return "", nil
	}
	change, err := planManagedBlock(filePath, tuskerPointerBegin, tuskerPointerEnd, renderTuskerPointerBlock(readmeLink, repoHasDocsTree(filepath.Dir(filePath))))
	if err != nil || change.Action == "unchanged" {
		return "", err
	}
	return change.Action, writeText(filePath, change.next)
}

// importsAgentsFile reports a CLAUDE.md that pulls in AGENTS.md with an
// `@AGENTS.md` line and has no Tusker block of its own: the block in
// AGENTS.md already reaches it, so a second copy would load twice.
func importsAgentsFile(filePath string) bool {
	if filepath.Base(filePath) != "CLAUDE.md" {
		return false
	}
	raw, err := os.ReadFile(filePath)
	if err != nil || strings.Contains(string(raw), tuskerPointerBegin) {
		return false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) == "@AGENTS.md" {
			return true
		}
	}
	return false
}

func relativeFromRepo(repoPath, vaultPath string) string {
	rel, err := filepath.Rel(repoPath, vaultPath)
	if err != nil {
		return vaultPath
	}
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return vaultPath
	}
	return filepath.ToSlash(rel)
}
