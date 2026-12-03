#!/usr/bin/env sh
# Build the CLI release archives for one version tag.
#
# Output in dist/releases/<version>/:
#   tusker_<version>_<os>_<arch>.tar.gz   one per platform
#   checksums.txt                         sha256 of every archive
#   sbom.cdx.json                         Go module bill of materials
#
# Archives are reproducible: same commit, same Go version, same bytes.
# Provenance comes from GitHub artifact attestations in the release workflow,
# so there is no signing key to manage here.
set -eu

root=${RELEASE_ROOT:-dist/releases}
version=${RELEASE_VERSION:-}
matrix=${RELEASE_MATRIX:-"darwin/arm64 darwin/amd64 linux/arm64 linux/amd64"}

RELEASE_VERSION=$version scripts/release-validate.sh --root "$root" --check-only
for tool in git go gzip python3; do
	command -v "$tool" >/dev/null 2>&1 || { printf '%s is required.\n' "$tool" >&2; exit 1; }
done

head=$(git rev-parse HEAD)
if [ "${RELEASE_ALLOW_UNTAGGED:-0}" != 1 ]; then
	tag_commit=$(git rev-parse "$version^{commit}" 2>/dev/null || true)
	[ "$tag_commit" = "$head" ] || { printf 'Tag %s does not point to HEAD %s.\n' "$version" "$head" >&2; exit 1; }
fi
[ -z "$(git status --porcelain --untracked-files=no)" ] || { printf '%s\n' 'Release requires a clean worktree.' >&2; exit 1; }
epoch=$(git show -s --format=%ct "$head")
export SOURCE_DATE_EPOCH=$epoch

if command -v gtar >/dev/null 2>&1; then gnu_tar=gtar
elif tar --version 2>/dev/null | grep -q 'GNU tar'; then gnu_tar=tar
else printf '%s\n' 'Reproducible archives need GNU tar (brew install gnu-tar).' >&2; exit 1
fi
if command -v sha256sum >/dev/null 2>&1; then sha256='sha256sum'
else sha256='shasum -a 256'
fi

mkdir -p "$root"
root_abs=$(CDPATH= cd -P "$root" && pwd -P)
final="$root_abs/$version"
[ ! -e "$final" ] && [ ! -L "$final" ] || { printf 'Refusing to overwrite %s.\n' "$final" >&2; exit 1; }
stage="$root_abs/.${version}.staging.$$"
cleanup() { rm -rf "${stage:-}"; }
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
mkdir "$stage"

python3 scripts/generate-release-sbom.py >"$stage/sbom.cdx.json"
python3 -m json.tool "$stage/sbom.cdx.json" >/dev/null || { printf '%s\n' 'SBOM is not valid JSON.' >&2; exit 1; }

for target in $matrix; do
	goos=${target%/*}; goarch=${target#*/}
	case "$goos/$goarch" in darwin/arm64|darwin/amd64|linux/arm64|linux/amd64) ;; *) printf 'Unsupported release target: %s\n' "$target" >&2; exit 1;; esac
	stem="tusker_${version}_${goos}_${goarch}"
	work="$stage/$stem"
	mkdir "$work"
	CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" go build -trimpath -buildvcs=false \
		-ldflags "-s -w -buildid= -X main.buildVersion=$version" -o "$work/tusker" ./cmd/tusker
	cp README.md LICENSE "$work/"
	( cd "$stage" && "$gnu_tar" --sort=name --mtime="@$epoch" --owner=0 --group=0 --numeric-owner \
		--mode='u+rw,go+rX' -cf - "$stem" | gzip -n >"$stem.tar.gz" )
	rm -rf "$work"
	printf 'built %s\n' "$stem.tar.gz"
done

( cd "$stage" && $sha256 *.tar.gz >checksums.txt )
mv "$stage" "$final"
stage=''
printf 'release artifacts: %s\n' "$final"
