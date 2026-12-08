package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// docsHookMarker identifies a pre-commit hook Tusker wrote, so install can
// refresh it and never overwrites someone else's hook.
const docsHookMarker = "# tusker:docs-pre-commit"

// docsPreCommitHook lints the staged snapshot, docs map included. It never
// stages anything: a stale map fails the commit and names `tusker docs map --staged`.
const docsPreCommitHook = `#!/bin/sh
` + docsHookMarker + ` (written by tusker hooks install; rerun it to refresh)
command -v tusker >/dev/null 2>&1 || { echo "pre-commit: tusker is not on PATH" >&2; exit 1; }
exec tusker check --only docs --staged
`

func hooksInstallCmd(args Args) error {
	vaultPath, err := resolveVaultPath(args, false)
	if err != nil {
		return err
	}
	repoRoot := v7RepoRoot(vaultPath)
	output, err := gitCombined(repoRoot, "rev-parse", "--path-format=absolute", "--git-path", "hooks", "--show-toplevel", "--git-common-dir")
	if err != nil {
		return tuskerError(errorInvalidArg, "hooks install needs a git work tree: "+err.Error())
	}
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) != 3 {
		return tuskerError(errorInvalidArg, "hooks install could not resolve the hooks directory: "+output)
	}
	hooksDir := lines[0]
	hookPath := filepath.Join(hooksDir, "pre-commit")
	// A global core.hooksPath resolves outside the repository; writing there
	// would install the hook for every repository on the machine.
	if !pathWithinResolved(lines[1], hooksDir) && !pathWithinResolved(lines[2], hooksDir) && !args.Bool("force") {
		return tuskerError(errorInvalidArg, "the hooks directory "+hooksDir+" is outside this repository (core.hooksPath set globally?); a hook there would run for every repository using it",
			withHint("set a repository hooks path (git config core.hooksPath .githooks) and rerun, or pass --force to write "+hookPath))
	}
	if existing, readErr := os.ReadFile(hookPath); readErr == nil && !strings.Contains(string(existing), docsHookMarker) && !args.Bool("force") {
		return tuskerError(errorAlreadyExists, "a pre-commit hook Tusker did not write exists at "+hookPath, withHint("add `tusker check --only docs --staged` to it yourself, or pass --force to replace it"))
	}
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(hookPath, []byte(docsPreCommitHook), 0o755); err != nil {
		return err
	}
	if args.Bool("json") {
		emitJSON(map[string]any{"ok": true, "path": hookPath})
		return nil
	}
	fmt.Printf("Installed pre-commit hook %s: lints the staged docs and fails when the staged docs map is stale.\n", hookPath)
	return nil
}
