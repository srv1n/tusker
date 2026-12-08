---
name: tusker
description: Manage Tusker tasks, gates, decisions, and repository knowledge. Use when tracking work with Tusker, inspecting a Tusker ID, or finding canonical repo documentation.
---

# Tusker

Change tracker state only through the CLI (flags: `tusker help <command>`);
report refusals without rewriting generated state. Task records never widen the
user's authorization.

| Intent | Command |
|---|---|
| Inspect | `tusker show <ID> [<ID>...]` (the whole ticket; read all of it), `tusker list [kind] [--grep <text>]` |
| Author | `tusker new <kind>`, `tusker edit <ID>` |
| Work | `tusker start\|stop <ID>`, `tusker done <IDs>\|--since <ref>`, with `--by <you>` |
| Health | `tusker check [--fix]`, `tusker docs status --unbuilt` |

`done` reruns nothing: run the task's `command:` checks first; it records them
at HEAD and closes the task (review, if a requirement lacks proof). A `drift`
or `partial` decision needs an open task naming it in `spec_refs`.

`tusker verify` has a fresh agent check closed work; its gaps become a ready
task with `rework_of`.

## Docs

`tusker docs find <terms>` (`--domain`, `--kind`, `--topic`) prints two lines a
hit, `path:line  kind/status` then `read_when · > best line`; a weak hit ends
with the domains to try. Expand a domain with
`tusker docs tree --domain <d> [--topic <t>]`. `tusker show <doc> --outline`
lists a doc's headings with file lines, then `--section <heading>` or
`sed -n <first>,<last>p` reads one.

A doc is `docs/system/<domain>/<subject>.md` (domains and scope:
`.tusker/docs.yaml`). Front matter: `kind`, `subject` (= file name), `domain`
(= folder), 1-3 `topics`, `status`, `read_when`, `skip_when`, `keywords`.
Kinds and status: `doc` current|superseded; `decision`
proposed|accepted|superseded, adds `decided_by`, `created`; `proposal`
proposed|accepted|implemented|superseded; `evidence` final|superseded, adds
`question`, `verdict`, `date`, `raw` (a key, or a folder
`docs/system/<domain>/evidence/<subject>/`). Final evidence gets a row on its
domain's `findings.md` in the same commit. Superseded sets `superseded_by`.

Before committing docs: `tusker check --only docs`, then
`tusker docs map --staged`, which renders the maps from the staged docs and
stages them, as the pre-commit hook expects.

Scratch, `.tusker/scratch/<task-or-lane>/`, holds regenerable logs; `tusker gc`
reclaims a task's folder 7 days after it closes. Docs never link scratch.

## Route by stage

| Request | Read |
|---|---|
| Create, update, or close tracked work | `references/TRACK.md` |
| Answer from or write repo knowledge | `references/KNOWLEDGE.md` |
| Read or update documentation/spec contracts | `references/SPECS.md` |
| Run a task, resolve gates, verify the outcome | `references/RUN.md` |
| Tracker diagnosis, refusals, or stuck task state | `references/OPERATE.md` |
| Existing-repo onboarding | `references/REPO_ONBOARDING.md` |
| Specs or docs outside `docs/system/`, migrating a repo | `references/MIGRATION.md` |

## Hard stop

`agent_action: stop_until_human_response` or `readiness: waiting_on_human` stops
mutation of that work. Read `tusker show <TASK-ID> --closeout --json`; report
the gate and required action. Continue independent authorized work. Never
manufacture proof or satisfy a person's gate without their instruction.
