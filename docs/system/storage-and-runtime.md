---
title: "Storage and runtime"
subject: storage-and-runtime
part_of: overview
status: canonical
describes: [cmd/tusker/runtime_store.go, cmd/tusker/v7_document_write.go, cmd/tusker/scratch_retention.go, cmd/tusker/purge.go, cmd/tusker/global_uninstall.go]
read_when: "Checking repository, tracker, or machine runtime storage boundaries."
skip_when: "You need task proof, scheduling, or document search behavior."
---
<!-- docs-check: ignore-path runs/ -->
<!-- docs-check: ignore-path .tusker/scratch/ -->
<!-- docs-check: ignore-path .tusker/_generated/ -->

# Storage and runtime

Tusker has repository state and machine state. They have different jobs.

## Repository state

The `.tusker/` directory travels with the repository.

| Path | Content |
| --- | --- |
| `config.yaml` | Current project configuration and policy. |
| `WORKFLOW.md` | Project work and runner policy. |
| `SKILL.md` | Project knowledge route. |
| `.tusker/work/` | Epics, tasks, gates, waves, decisions, and proposals. |
| `.tusker/knowledge/` | Durable project facts. |
| `.tusker/specs/` | Current approved change contracts and their source links. |
| `.tusker/specs/decisions/` | Durable decisions attached to a governing spec. |
| `.tusker/evidence/` | Durable evidence cards. |
| `.tusker/scratch/` | Temporary task files. |
| `.tusker/_generated/` | Disposable indexes and views. |

The CLI owns tracker mutations and state revisions.

Tracker writes use owner-only file locks outside the repository. `SKILL.md`
is the vault-wide material lock. When Tusker changes `SKILL.md`, one lock
covers both the file and the material epoch.

## Machine state

`DefaultStateRoot` uses `TUSKER_STATE_ROOT` when it is set. Otherwise, it uses
`~/Library/Application Support/tusker`. If the home directory is unavailable,
it uses the system temporary directory.

The `daemon.db` SQLite file stores project registration, runs, attempts,
sessions, leases, review results, execution records, and other runtime facts.
This database is shared by registered projects on the machine.

The machine `runs/` directory holds per-attempt prompts, raw runner output,
normalized events, and terminal status files. The daemon removes these files
seven days after the last attempt of a released, terminal run. The global Settings page
can purge eligible run files immediately. Files for unfinished or parked runs remain
available for retries, recovery, and pending decisions; task and attempt rows
remain in `daemon.db` after file expiry.

Project registration has separate `visible` and automation `enabled` choices.
Visibility controls only the main project strip. `tusker init` writes only
the repo; `tusker projects add` (or adding the project in the app) registers
it. Missing registrations remain inspectable and cannot terminate
reconciliation.

Every Background-work toggle persists actor, source, before/after state, and
time in `project_automation_audit` in the same transaction as the flip, so a
failed write changes nothing and never reports success. Changes made before
this audit existed keep an empty actor: unaudited history stays
unattributed, never guessed. `tusker projects set --dry-run --on` and
`tusker projects set --dry-run` preview the exact resume scope — armed
waves with eligible frontiers, active task-scoped directives, and excluded
waves with reasons — without arming or enabling anything; enabling resumes
that scope only. Disabling blocks new claims while admitted runs finish, and
re-enabling wakes the unchanged intent without losing directives or
duplicating attempts. The bounded-repair attempt ledger, once-only
escalations, and per-project reconcile schedules live in `daemon_settings`
and survive restart.

`process_inventory` holds one row per process Tusker starts (owner, kind, PID,
process group, start time, starter, last sign of life, end reason), and
`process_events` records every automatic or operator stop, report, adoption
and silent flag. Landing gates serialize on `landing-gate.slot` under the state
root; the operating system releases that lock when its holder dies.

## Reset boundary

`tusker reset --no-init --repo . --only-tusker-state` removes the known repository
tracker paths for one checkout. It does not clear `daemon.db`.

`tusker projects remove --id <PROJECT-ID>` deletes the project row and the
turn, external-loop, supervisor-decision, attempt, session, and run rows that
`RuntimeStore.RemoveProject` names. It does not delete every table that has a
project ID. Inspect the shared store when a full runtime purge is required.

Never delete the shared database to remove one project.

## Code sources

- `cmd/tusker/daemon.go`
- `cmd/tusker/runtime_store.go`
- `cmd/tusker/purge.go`
- `cmd/tusker/global_uninstall.go`
- `cmd/tusker/scratch_retention.go`
- `cmd/tusker/v7_document_write.go`
