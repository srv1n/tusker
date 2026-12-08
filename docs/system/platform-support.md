---
title: "Platform support"
subject: platform-support
part_of: overview
status: canonical
describes: [Makefile, scripts/release-build.sh, scripts/release-validate.sh, scripts/release-sign-macos.sh, scripts/setup-macos-signing-secrets.sh, scripts/install.sh, .github/workflows, cmd/tusker/daemon_service.go]
read_when: "Building, installing, or releasing Tusker on a particular operating system."
skip_when: "You need command usage or product behavior rather than build and release mechanics."
---
<!-- docs-check: ignore-path windows/amd64 -->

# Platform support

Tusker can run on desktop and server computers. Support differs by operating
system.

## Build tools

The local build uses Go and Bun 1.3.14. The macOS app also uses Swift. The
release script uses Go, Python 3 (for the SBOM), SHA-256 tools and GNU tar for
reproducible archives. The Serve UI is committed under `internal/serve/ui/dist`,
so a release build needs no Bun.

## macOS

The Makefile builds the CLI, daemon, Serve web app, and TuskerBar. TuskerBar is
an AppKit app. The daemon service installer uses launchd and the canonical
Application Support state root.

`make mac-app` builds and signs the app. It uses Developer ID when available
and ad-hoc signing otherwise. An ad-hoc build is for local use.

`make install` and `make mac-preview` refresh the CLI, Codex and Claude user
skills, TuskerBar, the bundled daemon, and the dormant launchd daemon executable
in one build. They stop an older launchd daemon before opening the newly
installed app.

## Linux

The release matrix builds the CLI for amd64 and arm64. The Go daemon and Serve
code are in the same binary. TuskerBar and the launchd installer do not apply.

## Windows

Not supported. The CLI does not compile for Windows (`internal/runner` has
Unix-only files), and the release matrix has no Windows target.

## Releases

Pushing a tag like `v0.1.0` runs `.github/workflows/release.yml`:

1. `scripts/release-build.sh` builds `tusker_<tag>_<os>_<arch>.tar.gz` for
   darwin and linux on arm64 and amd64, plus `checksums.txt` and
   `sbom.cdx.json`. The Linux archives are reproducible from the tagged commit.
2. `scripts/release-sign-macos.sh` signs the two macOS binaries on a macOS
   runner with the Developer ID certificate (hardened runtime, secure
   timestamp), notarizes them with the App Store Connect API key in the
   `APPLE_API_KEY`, `APPLE_API_KEY_ID` and `APPLE_API_ISSUER` secrets
   (`APPLE_ID` with an app-specific `APPLE_PASSWORD` also works), repacks their archives and rewrites `checksums.txt`.
   `scripts/setup-macos-signing-secrets.sh` copies the certificate from this
   Mac's keychain into the repo secrets, and with `NOTARY_KEY_FILE` and
   `NOTARY_ISSUER` set also the notary API key; rerun it when either renews.
3. GitHub records a build attestation for each final archive
   (`gh attestation verify <file> --repo srv1n/tusker`).
4. `scripts/install.sh` is run against the fresh archives on Linux arm64/amd64
   and macOS arm64/amd64, then `init` and `check` run in a scratch repo.
5. The GitHub release is created with all files. An existing release is never
   replaced.

Run the workflow by hand from the Actions tab for a dry run: it builds and tests
the installer as `v0.0.0-dryrun` and publishes nothing. `make tag-release
RELEASE_VERSION=vX.Y.Z` makes the tag locally; push it with `git push origin
vX.Y.Z`. The release does not run the test suite; keep `main` green before
tagging.

The installer only copies the binary and, when asked, the skill. It refuses to
replace a symlinked `tusker` (a source install). The Mac app is not released yet;
build it from source.

## Code sources

- `Makefile`
- `.github/workflows/ci.yml`
- `.github/workflows/release.yml`
- `scripts/release-build.sh`
- `scripts/release-validate.sh`
- `scripts/release-sign-macos.sh`
- `scripts/setup-macos-signing-secrets.sh`
- `scripts/install.sh`
- `cmd/tusker/daemon_service.go`
- `apps/mac/TuskerBar/scripts/build-app.sh`
