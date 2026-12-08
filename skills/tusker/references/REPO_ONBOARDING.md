# Existing Repository Onboarding

Inspect source, build files, tests, user instructions, and Git status. Identify
entry points, verification commands, supported platforms, local services, and
unresolved facts. Old plans are not evidence of current behavior.

## Storage Boundary

`.tusker/` holds tracker state and thin documentation pointers only;
product knowledge lives under `docs/system/` and product source stays
outside `.tusker/`.
Never reset an existing tracker without explicit authorization and a verified
export. `tusker reset --no-init --repo . --only-tusker-state` only previews deletion
until `--yes`; inspect every proposed path.

## Initialize

```sh
tusker init --yes
tusker check --fix
```

`init` creates `.tusker/` and the skill pointers in this repository and
nothing else.

`tusker done` runs task checks with your environment, 10 minutes each. When
builds take longer, set `verification: timeout:` in WORKFLOW.md.

## Canon

Every doc, proposal, decision and evidence record goes in
`docs/system/<domain>/<subject>.md`. List the domains (each with a one-line
`covers`) and the closed topic list in `.tusker/docs.yaml`; without that
list Tusker keeps the legacy layout (`docs/system/domains/<domain>/`,
`docs/system/proposals/`, `docs/system/decisions/`).

```sh
tusker new doc auth --kind proposal --domain platform --topics security \
  --read-when "Changing sign-in." --skip-when "You need billing."
tusker new doc auth-scope --kind decision --domain platform --topics security \
  --decided-by "<owner>" --read-when "..." --skip-when "..."
tusker docs find auth
```

Migrate old knowledge with `tusker docs adopt --migration` (preview first).
Knowledge outside `docs/system/` is not referenceable until migrated; follow
`references/MIGRATION.md`, never add pointer documents.
`.tusker/` holds tracker state and thin pointers only. Product decisions move
to documentation; work decisions stay with the tracker.

Record source-backed facts in `docs/system/` and track work as tasks
(`references/TRACK.md`). Run `tusker docs status --unbuilt`: every decision marked
`drift` or `partial` needs an owning task.

## Validate

```sh
tusker check --strict --json
```
