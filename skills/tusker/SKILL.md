---
name: tusker
description: Manage Tusker tasks, gates, decisions, and repository knowledge. Use when tracking work with Tusker, inspecting a Tusker ID, or finding canonical repo documentation.
---

# Tusker

Mutate tracker state only through the CLI; read flags with `tusker help <command>`.
Report refusals without rewriting generated state. Task records do not expand
the user's authorization. `.tusker/scratch/` is disposable: only regenerable logs and helper scripts, in
`.tusker/scratch/<TASK-ID>/` or `.tusker/scratch/<lane>/`; `tusker gc` removes
idle folders and loose files. Durable output goes to evidence. Interactive
sessions implement the work themselves: never launch a daemon or nested worker.

| Intent | Command |
|---|---|
| Inspect | `tusker show <ID>`, `tusker list [kind] [--grep <text>]`, `tusker list docs --unbuilt` |
| Author | `tusker new <kind>`, `tusker edit <ID>` |
| Work | `tusker start <ID>`, `tusker done <IDs>\|--since <ref>`, `tusker stop <ID>`, all with `--by <you>` |
| Health | `tusker check [--fix]` |

Commit your work, then `tusker done <ID> --by <you>`: it runs the task's
`command:` checks at HEAD and closes the task when all pass. You close your own
work; nobody else accepts it.

A person is needed only for what an agent cannot do (credentials, OAuth or
account access, payment, destructive external actions): create a blocking gate
with `tusker new gate --blocks <TASK-ID> ...` and continue other work.

Before reporting status, run `tusker list docs --unbuilt`. A decision marked
`drift` or `partial` must be owned by an open task whose `spec_refs` names it;
`tusker check` fails otherwise.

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
