#!/usr/bin/env sh
set -eu

repo=$(CDPATH= cd -- "$(dirname "$0")/../.." && pwd -P)
root=$(mktemp -d)
trap 'rm -rf -- "$root"' EXIT
cp "$repo/Makefile" "$root/Makefile"
cd "$root"

for path in internal/serve/ui/node_modules apps/mac/TuskerBar/.build .tools/pnpm; do
  mkdir -p "$path"
  touch "$path/output"
done
mkdir -p cmd/tusker dist artifacts internal/serve/ui/dist .tusker .git .tools/other
touch tusker cmd/tusker/tusker dist/tusker artifacts/tusker-codebase-old.zip
touch dist/.gitkeep artifacts/design.zip internal/serve/ui/dist/index.html
touch .tusker/task.md .git/keep .tools/other/keep cmd/tusker/main.go

make clean
make clean

for path in internal/serve/ui/node_modules apps/mac/TuskerBar/.build .tools/pnpm \
  tusker cmd/tusker/tusker dist/tusker artifacts/tusker-codebase-old.zip; do
  [ ! -e "$path" ] || { echo "FAIL: clean retained $path" >&2; exit 1; }
done
for path in dist/.gitkeep artifacts/design.zip internal/serve/ui/dist/index.html \
  .tusker/task.md .git/keep .tools/other/keep cmd/tusker/main.go; do
  [ -f "$path" ] || { echo "FAIL: clean removed $path" >&2; exit 1; }
done
printf '%s\n' 'PASS: clean removes only disposable paths and is repeatable'
