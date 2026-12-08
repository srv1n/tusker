---
schema: tusker.project-skill/v7
name: project-knowledge
kind: project_skill
description: "Find or update this repository's domain canon when a task needs repository-specific facts."
capsule:
  what: ""
  use_when: ""
  skip_when: ""
source_of_truth: [knowledge/domains]
---

# Project knowledge skill

Use this route for repository-specific facts. The Tusker operator skill owns
task lifecycle, proof, gates, and CLI procedures.

## Find the relevant canon

For tracked implementation, read the whole ticket with `tusker show <TASK-ID>` and its
governing sections; retain the complete acceptance and ownership contract.
An exact document reference can be read directly. Otherwise choose the
narrowest domain below: its `INDEX.md` locates the owning `CANON.md` section
or leaf. Expand only when the request or an unresolved fact needs more context.

## Domains

<!-- tusker:domains:begin -->
| Domain | Read when | Read first | Canon |
|---|---|---|---|
<!-- tusker:domains:end -->

## Repo Command Policy

Keep repository-specific validation, build-lock/status commands, token/noise
wrappers, and expensive-probe restrictions here or in the owning runbook.
Root `AGENTS.md` and `CLAUDE.md` use managed Tusker bootstrap pointers alongside
user-owned instructions; keep detailed procedures in their owning documents.

## Updating Canon

Update the owning canon or leaf when durable behavior, policy, or interfaces
change. Preserve decisions and source links; separate documented contracts,
inspected implementation, observed behavior, and unresolved facts.

## Forbidden Source Truth

Project canon stays under `knowledge/domains/`; raw external input belongs in
the owning domain's `sources/`. Product knowledge does not live in project
canon: current behavior goes in `docs/system/`, change specifications in
`docs/system/proposals/`, and product decisions in `docs/system/decisions/`.
Task records, proof logs, attempts, events, generated packets, runtime state,
and machine-local absolute paths are not project-skill source truth. Keep
`work/**`, `epics/**`, `evidence/**`, `attempts/**`, `events/**`, `_generated/**`,
`_system/**`, `dashboards/**`, and `.tusker-*` out of published canon. Work
and lifecycle decisions stay with the tracker; product decisions move to
`docs/system/decisions/` with stable subject identity.

## Validation

- `tusker check --only skills --strict --json` checks project skill routes and package hygiene.
- `tusker check --only validate --json` checks the domain layout and task-domain coverage.
