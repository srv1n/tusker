#!/usr/bin/env sh
# Install the Tusker CLI from a GitHub release.
set -eu

TUSKER_REPO="${TUSKER_REPO:-srv1n/tusker}"
TUSKER_VERSION="${TUSKER_VERSION:-}"
TUSKER_BIN_DIR="${TUSKER_BIN_DIR:-${HOME}/.local/bin}"
INSTALL_CODEX_USER=0
INSTALL_CLAUDE_USER=0
INSTALL_ALL_USER_SKILLS=0
INSTALL_REPO_PATH=""

usage() {
	cat <<'EOF'
Usage:
  curl -fsSL https://raw.githubusercontent.com/srv1n/tusker/main/scripts/install.sh | sh
  curl -fsSL https://raw.githubusercontent.com/srv1n/tusker/main/scripts/install.sh | sh -s -- --claude-user --codex-user
  curl -fsSL https://raw.githubusercontent.com/srv1n/tusker/main/scripts/install.sh | sh -s -- --version v0.1.0

Flags:
  --version <tag>     install this release tag (default: latest)
  --bin-dir <path>    put the binary here (default: ~/.local/bin)
  --claude-user       install the Tusker skill for Claude Code (~/.claude/skills/tusker)
  --codex-user        install the Tusker skill for Codex (~/.agents/skills/tusker)
  --all-user-skills   refresh every Tusker skill already installed for this user
  --repo <path>       also install the skill into one repository
  --github-repo <r>   download from another GitHub repo (default: srv1n/tusker)
  --help              show this help

Supports macOS and Linux on arm64 and amd64. The download is checked against the
release's checksums.txt. If the GitHub CLI (gh) is installed and logged in, the
build attestation is verified too.
EOF
}

while [ "$#" -gt 0 ]; do
	case "$1" in
		--version) TUSKER_VERSION="$2"; shift 2 ;;
		--bin-dir) TUSKER_BIN_DIR="$2"; shift 2 ;;
		--repo) INSTALL_REPO_PATH="$2"; shift 2 ;;
		--codex-user) INSTALL_CODEX_USER=1; shift ;;
		--claude-user) INSTALL_CLAUDE_USER=1; shift ;;
		--all-user-skills) INSTALL_ALL_USER_SKILLS=1; shift ;;
		--github-repo) TUSKER_REPO="$2"; shift 2 ;;
		--help|-h) usage; exit 0 ;;
		*) printf 'Unknown flag: %s\n\n' "$1" >&2; usage >&2; exit 1 ;;
	esac
done

fail() { printf 'tusker install: %s\n' "$*" >&2; exit 1; }

for tool in curl tar awk install uname mktemp; do
	command -v "$tool" >/dev/null 2>&1 || fail "missing required command: $tool"
done
if command -v sha256sum >/dev/null 2>&1; then sha256() { sha256sum "$1" | awk '{print tolower($1)}'; }
elif command -v shasum >/dev/null 2>&1; then sha256() { shasum -a 256 "$1" | awk '{print tolower($1)}'; }
else fail 'missing sha256sum or shasum'
fi

case "$(uname -s)" in
	Darwin) os=darwin ;;
	Linux) os=linux ;;
	*) fail "unsupported OS: $(uname -s). Build from source instead: https://github.com/${TUSKER_REPO}/blob/main/INSTALL.md" ;;
esac
case "$(uname -m)" in
	x86_64|amd64) arch=amd64 ;;
	arm64|aarch64) arch=arm64 ;;
	*) fail "unsupported CPU: $(uname -m)" ;;
esac

api_url="${TUSKER_API_URL:-https://api.github.com}"
download_root="${TUSKER_DOWNLOAD_ROOT:-https://github.com/${TUSKER_REPO}/releases/download}"

if [ -z "$TUSKER_VERSION" ]; then
	TUSKER_VERSION=$(curl -fsSL "${api_url}/repos/${TUSKER_REPO}/releases/latest" \
		| awk -F'"' '/"tag_name"[[:space:]]*:/ { print $4; exit }') || true
	[ -n "$TUSKER_VERSION" ] || fail "could not find the latest release of ${TUSKER_REPO}"
fi
case "$TUSKER_VERSION" in
	v[0-9]*) ;;
	*) fail "release tags look like v0.1.0, got: $TUSKER_VERSION" ;;
esac
case "$TUSKER_VERSION" in
	*[!A-Za-z0-9.+-]*) fail "invalid release tag: $TUSKER_VERSION" ;;
esac

stem="tusker_${TUSKER_VERSION}_${os}_${arch}"
asset="${stem}.tar.gz"
tmpdir=$(mktemp -d 2>/dev/null || mktemp -d -t tusker-install)
staged=''
cleanup() { [ -z "$staged" ] || rm -f "$staged"; rm -rf "$tmpdir"; }
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

printf 'Downloading Tusker %s for %s/%s...\n' "$TUSKER_VERSION" "$os" "$arch"
curl -fsSL -o "$tmpdir/$asset" "${download_root}/${TUSKER_VERSION}/${asset}" || fail "download failed: ${download_root}/${TUSKER_VERSION}/${asset}"
curl -fsSL -o "$tmpdir/checksums.txt" "${download_root}/${TUSKER_VERSION}/checksums.txt" || fail 'could not download checksums.txt'

expected=$(awk -v name="$asset" '$2 == name || $2 == "*" name { n++; sum = tolower($1) } END { if (n == 1) print sum }' "$tmpdir/checksums.txt")
[ "${#expected}" -eq 64 ] || fail "checksums.txt has no single entry for $asset"
actual=$(sha256 "$tmpdir/$asset")
[ "$actual" = "$expected" ] || fail "checksum mismatch for $asset (expected $expected, got $actual)"
printf 'Checksum OK.\n'

if [ "${TUSKER_SKIP_ATTESTATION:-0}" != 1 ] && command -v gh >/dev/null 2>&1 && gh auth status >/dev/null 2>&1; then
	gh attestation verify "$tmpdir/$asset" --repo "$TUSKER_REPO" >/dev/null 2>&1 \
		|| fail "GitHub build attestation did not verify for $asset"
	printf 'Build attestation OK (built by GitHub Actions in %s).\n' "$TUSKER_REPO"
fi

unexpected=$(tar -tzf "$tmpdir/$asset" | awk -v root="$stem" '$0 != root && $0 != root "/" && index($0, root "/") != 1')
[ -z "$unexpected" ] || fail "archive has unexpected entries: $unexpected"
case "$(tar -tzf "$tmpdir/$asset")" in *..*) fail 'archive has unsafe paths' ;; esac
mkdir "$tmpdir/extract"
tar -xzf "$tmpdir/$asset" -C "$tmpdir/extract"
binary="$tmpdir/extract/$stem/tusker"
[ -f "$binary" ] && [ ! -L "$binary" ] || fail 'archive did not contain the tusker binary'

mkdir -p "$TUSKER_BIN_DIR"
bin_dir=$(CDPATH= cd -P "$TUSKER_BIN_DIR" && pwd -P)
target="$bin_dir/tusker"
[ ! -L "$target" ] || fail "$target is a symlink (probably a source install). Remove it first, or keep using make install-user."
staged="$bin_dir/.tusker.install.$$"
install -m 0755 "$binary" "$staged"
got=$("$staged" version 2>/dev/null | awk 'NR == 1 { print $2 }') || true
[ "$got" = "$TUSKER_VERSION" ] || fail "downloaded binary reports version '$got', expected $TUSKER_VERSION"
mv -f "$staged" "$target"
staged=''
printf 'Installed %s\n' "$target"

case ":$PATH:" in
	*":$bin_dir:"*|*":$TUSKER_BIN_DIR:"*) ;;
	*) printf 'Note: %s is not on your PATH. Add it to your shell profile.\n' "$TUSKER_BIN_DIR" ;;
esac

if [ "$INSTALL_CODEX_USER" -eq 1 ] || [ "$INSTALL_CLAUDE_USER" -eq 1 ]; then
	set -- install --no-bin --skill-mode copy
	[ "$INSTALL_CODEX_USER" -eq 0 ] || set -- "$@" --codex-user
	[ "$INSTALL_CLAUDE_USER" -eq 0 ] || set -- "$@" --claude-user
	"$target" "$@"
fi
if [ "$INSTALL_ALL_USER_SKILLS" -eq 1 ]; then
	"$target" install --no-bin --all-user-skills
fi
if [ -n "$INSTALL_REPO_PATH" ]; then
	"$target" install --repo "$INSTALL_REPO_PATH" --no-bin --skill-mode copy
fi

printf 'Tusker %s is ready. Next, in your project: tusker init --yes\n' "$TUSKER_VERSION"
