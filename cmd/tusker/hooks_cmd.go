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

// docsPreCommitHook lints staged docs and, when a managed doc changed,
// regenerates the docs map and stages the generated map files.
const docsPreCommitHook = `#!/bin/sh
` + docsHookMarker + ` (written by tusker hooks install; rerun it to refresh)
if command -v tusker >/dev/null 2>&1; then TUSKER=tusker; else TUSKER=%q; fi
"$TUSKER" check --only docs --staged || exit 1
if git diff --cached --name-only --diff-filter=ACMRD -- docs/system | grep -v 'INDEX\.md$' | grep -q '\.md$'; then
  "$TUSKER" docs map >/dev/null || exit 1
  for file in docs/system/INDEX.md docs/system/*/INDEX.md docs/system/graph.json; do
    [ -f "$file" ] && git add -- "$file"
  done
fi
exit 0
`

func hooksInstallCmd(args Args) error {
	vaultPath, err := resolveVaultPath(args, false)
	if err != nil {
		return err
	}
	repoRoot := v7RepoRoot(vaultPath)
	output, err := gitCombined(repoRoot, "rev-parse", "--git-path", "hooks")
	if err != nil {
		return tuskerError(errorInvalidArg, "hooks install needs a git work tree: "+err.Error())
	}
	hooksDir := strings.TrimSpace(output)
	if !filepath.IsAbs(hooksDir) {
		hooksDir = filepath.Join(repoRoot, hooksDir)
	}
	hookPath := filepath.Join(hooksDir, "pre-commit")
	if existing, readErr := os.ReadFile(hookPath); readErr == nil && !strings.Contains(string(existing), docsHookMarker) && !args.Bool("force") {
		return tuskerError(errorAlreadyExists, "a pre-commit hook Tusker did not write exists at "+hookPath, withHint("add `tusker check --only docs --staged` to it yourself, or pass --force to replace it"))
	}
	executable, err := os.Executable()
	if err != nil {
		executable = "tusker"
	}
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(hookPath, []byte(fmt.Sprintf(docsPreCommitHook, executable)), 0o755); err != nil {
		return err
	}
	if args.Bool("json") {
		emitJSON(map[string]any{"ok": true, "path": hookPath})
		return nil
	}
	fmt.Printf("Installed pre-commit hook %s: lints staged docs and regenerates the docs map when managed docs change.\n", hookPath)
	return nil
}
