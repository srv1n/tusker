package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	skillbundle "tusker/skills/tusker"
)

// Tusker keeps one generated block current in the user's global agent
// instruction file and, with --repo or consent, in a repo's AGENTS.md and
// CLAUDE.md. It only ever writes when the user said so: the
// manage_instructions key in the user config, a flag, or a one-time TTY answer.
const (
	globalInstructionsBegin = "<!-- tusker:global:begin -->"
	globalInstructionsEnd   = "<!-- tusker:global:end -->"
	manageInstructionsKey   = "manage_instructions"
	manageInstructionsNone  = "none"
)

var manageInstructionsLine = regexp.MustCompile(`^` + manageInstructionsKey + `:\s*(\S*)`)

// manageInstructions is the consent: global, repo, both, or none.
type manageInstructions string

func (m manageInstructions) global() bool { return m == "global" || m == "both" }
func (m manageInstructions) repo() bool   { return m == "repo" || m == "both" }

func parseManageInstructions(raw string) (manageInstructions, error) {
	switch value := strings.ToLower(strings.Trim(strings.TrimSpace(raw), `"'`)); value {
	case "global", "repo", "both", manageInstructionsNone:
		return manageInstructions(value), nil
	case "":
		return manageInstructionsNone, nil
	default:
		return "", tuskerError(errorInvalidArg, "manage_instructions must be global, repo, both or none, got: "+raw)
	}
}

// storedManageInstructions reads the consent from the user config; ok is
// false when the user has never answered.
func storedManageInstructions() (manageInstructions, bool, error) {
	raw, err := os.ReadFile(userGlobalTuskerConfigPath())
	if errors.Is(err, os.ErrNotExist) {
		return manageInstructionsNone, false, nil
	}
	if err != nil {
		return manageInstructionsNone, false, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if match := manageInstructionsLine.FindStringSubmatch(line); match != nil {
			mode, err := parseManageInstructions(match[1])
			return mode, err == nil, err
		}
	}
	return manageInstructionsNone, false, nil
}

// storeManageInstructions sets the top-level key in the user config and
// leaves every other line as it was.
func storeManageInstructions(mode manageInstructions) error {
	path := userGlobalTuskerConfigPath()
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	entry := manageInstructionsKey + ": " + string(mode)
	lines := strings.Split(string(raw), "\n")
	for i, line := range lines {
		if manageInstructionsLine.MatchString(line) {
			lines[i] = entry
			return writeText(path, strings.Join(lines, "\n"))
		}
	}
	content := string(raw)
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	return writeText(path, content+entry+"\n")
}

// resolveManageInstructions decides this run's consent: the flag (stored for
// next time unless dry-run), else the stored answer, else one question on a
// TTY, else none.
func resolveManageInstructions(args Args, in io.Reader, interactive bool) (manageInstructions, error) {
	if flag := strings.TrimSpace(args.String("manage-instructions")); flag != "" {
		mode, err := parseManageInstructions(flag)
		if err != nil {
			return "", err
		}
		if !args.Bool("dry-run") {
			if err := storeManageInstructions(mode); err != nil {
				return "", err
			}
		}
		return mode, nil
	}
	if mode, ok, err := storedManageInstructions(); err != nil || ok {
		return mode, err
	}
	if !interactive || args.Bool("json") || args.Bool("dry-run") {
		return manageInstructionsNone, nil
	}
	fmt.Printf("Keep Tusker's instruction block current in your global agent file (%s) and in repo AGENTS.md/CLAUDE.md?\nAnswer both, global, repo or none [none]: ", strings.Join(globalInstructionFiles(), ", "))
	answer, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	mode, err := parseManageInstructions(answer)
	if err != nil {
		return "", err
	}
	if err := storeManageInstructions(mode); err != nil {
		return "", err
	}
	fmt.Printf("Saved %s: %s in %s\n", manageInstructionsKey, mode, userGlobalTuskerConfigPath())
	return mode, nil
}

// globalInstructionFiles lists the real global instruction files: each
// harness file that exists, symlinks resolved and duplicates dropped, or the
// Claude file when none exists yet. Writing the resolved path keeps a
// symlinked harness file a symlink.
func globalInstructionFiles() []string {
	home := userHomeDir()
	var files []string
	for _, candidate := range []string{
		filepath.Join(home, ".claude", "CLAUDE.md"),
		filepath.Join(home, ".codex", "AGENTS.md"),
		filepath.Join(home, ".gemini", "GEMINI.md"),
	} {
		resolved, err := filepath.EvalSymlinks(candidate)
		if err != nil || containsString(files, resolved) {
			continue
		}
		files = append(files, resolved)
	}
	if len(files) == 0 {
		files = append(files, filepath.Join(home, ".claude", "CLAUDE.md"))
	}
	return files
}

func renderGlobalInstructionsBlock() (string, error) {
	body, err := skillbundle.GetAsset("snippets/global-instructions.md")
	if err != nil {
		return "", err
	}
	return globalInstructionsBegin + "\n" + strings.TrimRight(body, "\n") + "\n" + globalInstructionsEnd, nil
}

// replaceManagedBlock swaps the begin..end block in content for block, or
// appends block after a blank line when content has none. Text outside the
// markers is never touched.
func replaceManagedBlock(content, begin, end, block string) string {
	if content == "" {
		return block + "\n"
	}
	start := strings.Index(content, begin)
	stop := strings.Index(content, end)
	if start != -1 && stop > start {
		return content[:start] + block + content[stop+len(end):]
	}
	return strings.TrimRight(content, " \t\r\n") + "\n\n" + block + "\n"
}

// managedBlockChange is one planned edit of an instruction file.
type managedBlockChange struct {
	Path    string `json:"path"`
	Action  string `json:"action"`
	current string
	next    string
}

func planManagedBlock(path, begin, end, block string) (managedBlockChange, error) {
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return managedBlockChange{}, err
	}
	change := managedBlockChange{Path: path, current: string(raw)}
	change.next = replaceManagedBlock(change.current, begin, end, block)
	switch {
	case change.next == change.current:
		change.Action = "unchanged"
	case errors.Is(err, os.ErrNotExist):
		change.Action = "created"
	default:
		change.Action = "updated"
	}
	return change, nil
}

// diff prints the managed block lines that change, old then new.
func (c managedBlockChange) diff(begin, end string) string {
	block := func(content string) []string {
		start := strings.Index(content, begin)
		stop := strings.Index(content, end)
		if start == -1 || stop < start {
			return nil
		}
		return strings.Split(content[start:stop+len(end)], "\n")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "--- %s\n+++ %s (%s)\n", c.Path, c.Path, c.Action)
	for _, line := range block(c.current) {
		b.WriteString("-" + line + "\n")
	}
	for _, line := range block(c.next) {
		b.WriteString("+" + line + "\n")
	}
	return b.String()
}

// planInstructionBlocks lists the block edits consent allows: the global
// files, and the repo's AGENTS.md and CLAUDE.md where they already carry a
// Tusker block (install never adds one to a repo that has none without --repo).
func planInstructionBlocks(mode manageInstructions, repoRoot string) ([]managedBlockChange, error) {
	var changes []managedBlockChange
	if mode.global() {
		block, err := renderGlobalInstructionsBlock()
		if err != nil {
			return nil, err
		}
		for _, path := range globalInstructionFiles() {
			change, err := planManagedBlock(path, globalInstructionsBegin, globalInstructionsEnd, block)
			if err != nil {
				return nil, err
			}
			changes = append(changes, change)
		}
	}
	if mode.repo() && repoRoot != "" {
		vaultPath, err := repoTuskerVaultPath(repoRoot, "")
		if err != nil {
			return nil, err
		}
		block := renderTuskerPointerBlock(repoTuskerReadmeLink(repoRoot, vaultPath), repoHasDocsTree(repoRoot))
		for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
			path := filepath.Join(repoRoot, name)
			if raw, err := os.ReadFile(path); err != nil || !strings.Contains(string(raw), tuskerPointerBegin) {
				continue
			}
			change, err := planManagedBlock(path, tuskerPointerBegin, tuskerPointerEnd, block)
			if err != nil {
				return nil, err
			}
			changes = append(changes, change)
		}
	}
	return changes, nil
}

// applyInstructionBlocks writes the changed files, or with dryRun prints
// their diffs, and returns the files it changed (or would change).
func applyInstructionBlocks(changes []managedBlockChange, dryRun, quiet bool) ([]managedBlockChange, error) {
	var changed []managedBlockChange
	for _, change := range changes {
		if change.Action == "unchanged" {
			continue
		}
		changed = append(changed, change)
		begin, end := globalInstructionsBegin, globalInstructionsEnd
		if strings.Contains(change.next, tuskerPointerBegin) && !strings.Contains(change.next, globalInstructionsBegin) {
			begin, end = tuskerPointerBegin, tuskerPointerEnd
		}
		if dryRun {
			if !quiet {
				fmt.Print(change.diff(begin, end))
			}
			continue
		}
		if err := writeText(change.Path, change.next); err != nil {
			return changed, err
		}
		if !quiet {
			fmt.Printf("%s Tusker instruction block in %s\n", capitalize(change.Action), change.Path)
		}
	}
	return changed, nil
}
