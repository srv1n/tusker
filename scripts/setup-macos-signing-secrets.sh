#!/usr/bin/env bash
# Copy this Mac's Developer ID Application certificate into the GitHub Actions
# secrets the release workflow uses to sign the macOS binaries. Nothing secret
# is printed; the exported key lives only in a private temp dir that is removed.
#
# Usage: scripts/setup-macos-signing-secrets.sh [owner/repo]
#
# Sets APPLE_CERTIFICATE (base64 .p12), APPLE_CERTIFICATE_PASSWORD (random),
# APPLE_SIGNING_IDENTITY and APPLE_TEAM_ID.
#
# For notarization, point NOTARY_KEY_FILE at an App Store Connect API key
# (AuthKey_<KEYID>.p8, any role that can notarize) and NOTARY_ISSUER at its
# issuer ID; the script checks the key against Apple's notary service and sets
# APPLE_API_KEY, APPLE_API_KEY_ID and APPLE_API_ISSUER:
#   NOTARY_KEY_FILE=~/path/AuthKey_ABC123.p8 NOTARY_ISSUER=<uuid> \
#     scripts/setup-macos-signing-secrets.sh
# macOS may ask you to allow the keychain export.
set -euo pipefail

repo=${1:-srv1n/tusker}
fail() { printf 'setup-macos-signing-secrets: %s\n' "$*" >&2; exit 1; }
for tool in security /usr/bin/openssl gh base64; do command -v "$tool" >/dev/null || fail "missing $tool"; done

identity=$(security find-identity -v -p codesigning | sed -nE 's/.*"(Developer ID Application: [^"]+)".*/\1/p' | head -n1)
[[ -n "$identity" ]] || fail 'no Developer ID Application identity in the keychain'
team=$(printf '%s' "$identity" | sed -nE 's/.*\(([A-Z0-9]{10})\)$/\1/p')
[[ -n "$team" ]] || fail "could not read the team ID from: $identity"

umask 077
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
export EXPORT_PW P12_PW
EXPORT_PW=$(/usr/bin/openssl rand -hex 24)
P12_PW=$(/usr/bin/openssl rand -hex 24)

# The keychain exports every identity at once; keep only the Developer ID one.
security export -t identities -f pkcs12 -P "$EXPORT_PW" -o "$work/all.p12" >/dev/null
/usr/bin/openssl pkcs12 -in "$work/all.p12" -passin env:EXPORT_PW -nodes -out "$work/all.pem" 2>/dev/null
/usr/bin/python3 -I - "$work/all.pem" "$work" "$identity" <<'PY'
import re, subprocess, sys
pem, out, identity = sys.argv[1], sys.argv[2], sys.argv[3]
blocks = re.findall(r"(Bag Attributes.*?-----END [A-Z ]+-----)", open(pem).read(), re.S)
strip = lambda b: b[b.index("-----BEGIN"):] + "\n"
def pubkey(args, block):
    r = subprocess.run(["/usr/bin/openssl", *args], input=strip(block).encode(), capture_output=True)
    return r.stdout if r.returncode == 0 else None
certs = [b for b in blocks if "CERTIFICATE-----" in b and identity in b]
if len(certs) != 1:
    sys.exit("expected one certificate for the identity, found %d" % len(certs))
want = pubkey(["x509", "-noout", "-pubkey"], certs[0])
keys = [b for b in blocks if "PRIVATE KEY-----" in b and want and pubkey(["pkey", "-pubout"], b) == want]
# The same key can sit in the keychain more than once; any copy will do.
if not keys:
    sys.exit("no private key matches the identity's certificate")
open(out + "/cert.pem", "w").write(strip(certs[0]))
open(out + "/key.pem", "w").write(strip(keys[0]))
PY
/usr/bin/openssl pkcs12 -export -in "$work/cert.pem" -inkey "$work/key.pem" \
	-passout env:P12_PW -out "$work/devid.p12" 2>/dev/null

# Prove the bundle imports before uploading it.
security create-keychain -p check "$work/check.keychain" >/dev/null
security import "$work/devid.p12" -k "$work/check.keychain" -P "$P12_PW" -T /usr/bin/codesign >/dev/null
security delete-keychain "$work/check.keychain"

base64 <"$work/devid.p12" | tr -d '\n' | gh secret set APPLE_CERTIFICATE -R "$repo"
printf '%s' "$P12_PW" | gh secret set APPLE_CERTIFICATE_PASSWORD -R "$repo"
printf '%s' "$identity" | gh secret set APPLE_SIGNING_IDENTITY -R "$repo"
printf '%s' "$team" | gh secret set APPLE_TEAM_ID -R "$repo"
printf 'Set signing secrets on %s for %s.\n' "$repo" "$identity"

if [[ -n "${NOTARY_KEY_FILE:-}" ]]; then
	[[ -f "$NOTARY_KEY_FILE" ]] || fail "no file at NOTARY_KEY_FILE"
	[[ -n "${NOTARY_ISSUER:-}" ]] || fail 'NOTARY_ISSUER is required with NOTARY_KEY_FILE'
	key_id=$(basename "$NOTARY_KEY_FILE" .p8)
	key_id=${key_id#AuthKey_}
	xcrun notarytool history --key "$NOTARY_KEY_FILE" --key-id "$key_id" --issuer "$NOTARY_ISSUER" >/dev/null 2>&1 ||
		fail "Apple's notary service rejected API key $key_id"
	gh secret set APPLE_API_KEY -R "$repo" <"$NOTARY_KEY_FILE"
	printf '%s' "$key_id" | gh secret set APPLE_API_KEY_ID -R "$repo"
	printf '%s' "$NOTARY_ISSUER" | gh secret set APPLE_API_ISSUER -R "$repo"
	printf 'Set notarization secrets on %s for API key %s.\n' "$repo" "$key_id"
fi
