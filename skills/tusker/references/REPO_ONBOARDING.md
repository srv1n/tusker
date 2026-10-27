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

Current behavior goes in `docs/system/` (per domain under
`docs/system/domains/<domain>/`), change specifications in
`docs/system/proposals/`, and product decisions in `docs/system/decisions/`:

```sh
tusker new doc auth --kind proposal
tusker new doc auth-scope --kind decision --decides-for auth
tusker list docs --grep auth
```

Cold-reader answers: document current behavior in `docs/system/` (new domain
chapter via `tusker new doc <subject> --kind doc --domain <name>`); propose
a change in `docs/system/proposals/`; record a settled product decision in
`docs/system/decisions/`; migrate old knowledge with
`tusker docs adopt --migration` (preview first). Knowledge outside
`docs/system/` is not referenceable until migrated; follow
`references/MIGRATION.md`, never add pointer documents.
`.tusker/` holds tracker state and thin pointers only. Product decisions move
to documentation; work decisions stay with the tracker.

Record source-backed facts in `docs/system/` and track work as tasks
(`references/TRACK.md`). Run `tusker list docs --unbuilt`: every decision marked
`drift` or `partial` needs an owning task.

## Validate

```sh
tusker check --strict --json
```
