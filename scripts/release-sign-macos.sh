#!/usr/bin/env bash
# Sign (and, when credentials are set, notarize) the macOS binaries in a release
# bundle, then repack their archives and rewrite checksums.txt.
#
# Usage: scripts/release-sign-macos.sh <bundle-dir>
#
#   APPLE_SIGNING_IDENTITY  required; a "Developer ID Application: ..." identity
#                           in the current keychain search list
#   APPLE_API_KEY, APPLE_API_KEY_ID, APPLE_API_ISSUER
#                           optional; an App Store Connect API key (.p8 contents,
#                           key ID, issuer ID). When all three are set the signed
#                           binaries are submitted to Apple's notary service
#   APPLE_ID, APPLE_PASSWORD, APPLE_TEAM_ID
#                           optional fallback; an Apple ID with an app-specific
#                           password, used when no API key is set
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

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

notary_auth=()
if [[ -n "${APPLE_API_KEY:-}" && -n "${APPLE_API_KEY_ID:-}" && -n "${APPLE_API_ISSUER:-}" ]]; then
	( umask 077 && printf '%s\n' "$APPLE_API_KEY" >"$work/notary-key.p8" )
	notary_auth=(--key "$work/notary-key.p8" --key-id "$APPLE_API_KEY_ID" --issuer "$APPLE_API_ISSUER")
elif [[ -n "${APPLE_ID:-}" && -n "${APPLE_PASSWORD:-}" && -n "${APPLE_TEAM_ID:-}" ]]; then
	notary_auth=(--apple-id "$APPLE_ID" --password "$APPLE_PASSWORD" --team-id "$APPLE_TEAM_ID")
elif [[ "${RELEASE_REQUIRE_NOTARY:-0}" == 1 ]]; then
	fail 'notarization required but neither the APPLE_API_KEY trio nor the APPLE_ID trio is set'
fi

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

if ((${#notary_auth[@]})); then
	mkdir "$work/notary"
	for bin in "${binaries[@]}"; do
		cp -p "$bin" "$work/notary/$(basename "$(dirname "$bin")")"
	done
	( cd "$work" && ditto -c -k --keepParent notary notary.zip )
	xcrun notarytool submit "$work/notary.zip" "${notary_auth[@]}" \
		--wait --timeout 30m --output-format json >"$work/notary.json"
	status=$(/usr/bin/python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("status",""))' "$work/notary.json")
	[[ "$status" == Accepted ]] || { cat "$work/notary.json" >&2; fail "notarization status: ${status:-unknown}"; }
	printf 'notarized %d binaries\n' "${#binaries[@]}"
else
	printf 'notarization skipped (no APPLE_API_KEY or APPLE_ID credentials)\n'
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
