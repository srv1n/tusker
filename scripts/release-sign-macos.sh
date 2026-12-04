#!/usr/bin/env bash
# Sign (and, when credentials are set, notarize) the macOS binaries in a release
# bundle, then repack their archives and rewrite checksums.txt.
#
# Usage: scripts/release-sign-macos.sh <bundle-dir>
#
#   APPLE_SIGNING_IDENTITY  required; a "Developer ID Application: ..." identity
#                           in the current keychain search list
#   APPLE_ID, APPLE_PASSWORD, APPLE_TEAM_ID
#                           optional; when all three are set the signed binaries
#                           are submitted to Apple's notary service
#   RELEASE_REQUIRE_NOTARY=1
#                           fail instead of skipping notarization
set -euo pipefail

bundle=${1:?usage: release-sign-macos.sh <bundle-dir>}
identity=${APPLE_SIGNING_IDENTITY:-}
fail() { printf 'release-sign-macos: %s\n' "$*" >&2; exit 1; }

[[ "$(uname -s)" == Darwin ]] || fail 'must run on macOS'
[[ -n "$identity" ]] || fail 'APPLE_SIGNING_IDENTITY is required'
[[ "$identity" == "Developer ID Application:"* ]] || fail 'APPLE_SIGNING_IDENTITY must be a Developer ID Application identity'
[[ -f "$bundle/checksums.txt" ]] || fail "no checksums.txt in $bundle"
shopt -s nullglob
archives=("$bundle"/tusker_*_darwin_*.tar.gz)
((${#archives[@]})) || fail "no darwin archives in $bundle"

notarize=0
if [[ -n "${APPLE_ID:-}" && -n "${APPLE_PASSWORD:-}" && -n "${APPLE_TEAM_ID:-}" ]]; then
	notarize=1
elif [[ "${RELEASE_REQUIRE_NOTARY:-0}" == 1 ]]; then
	fail 'notarization required but APPLE_ID, APPLE_PASSWORD or APPLE_TEAM_ID is unset'
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

binaries=()
for archive in "${archives[@]}"; do
	name=$(basename "$archive" .tar.gz)
	mkdir "$work/$name"
	tar -xzf "$archive" -C "$work/$name"
	bin="$work/$name/$name/tusker"
	[[ -f "$bin" ]] || fail "$archive has no $name/tusker"
	codesign --force --sign "$identity" --identifier dev.tusker.cli \
		--options runtime --timestamp "$bin"
	codesign --verify --strict --verbose=2 "$bin"
	binaries+=("$bin")
	printf 'signed %s\n' "$name"
done

if ((notarize)); then
	mkdir "$work/notary"
	for bin in "${binaries[@]}"; do
		cp -p "$bin" "$work/notary/$(basename "$(dirname "$bin")")"
	done
	( cd "$work" && ditto -c -k --keepParent notary notary.zip )
	xcrun notarytool submit "$work/notary.zip" --apple-id "$APPLE_ID" \
		--password "$APPLE_PASSWORD" --team-id "$APPLE_TEAM_ID" \
		--wait --timeout 30m --output-format json >"$work/notary.json"
	status=$(/usr/bin/python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("status",""))' "$work/notary.json")
	[[ "$status" == Accepted ]] || { cat "$work/notary.json" >&2; fail "notarization status: ${status:-unknown}"; }
	printf 'notarized %d binaries\n' "${#binaries[@]}"
else
	printf 'notarization skipped (APPLE_ID, APPLE_PASSWORD and APPLE_TEAM_ID not all set)\n'
fi

# Repack with the original entry order, modes and timestamps, so only the
# signed binary bytes differ from the unsigned archive.
for archive in "${archives[@]}"; do
	name=$(basename "$archive" .tar.gz)
	/usr/bin/python3 -I - "$archive" "$work/$name" <<'PY'
import gzip, io, os, sys, tarfile
archive, root = sys.argv[1], sys.argv[2]
with tarfile.open(archive, "r:gz") as src:
    members = src.getmembers()
buf = io.BytesIO()
with tarfile.open(fileobj=buf, mode="w", format=tarfile.GNU_FORMAT) as out:
    for m in members:
        path = os.path.join(root, m.name)
        if m.isfile():
            data = open(path, "rb").read()
            m.size = len(data)
            out.addfile(m, io.BytesIO(data))
        else:
            out.addfile(m)
with open(archive, "wb") as f:
    with gzip.GzipFile(filename="", mode="wb", fileobj=f, mtime=0) as gz:
        gz.write(buf.getvalue())
PY
done

( cd "$bundle" && shasum -a 256 tusker_*.tar.gz >checksums.txt )
printf 'rewrote %s/checksums.txt\n' "$bundle"
