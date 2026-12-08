

## Commit authorship

- Commit as the configured git user with the local git/GitHub credentials.
- Never add AI attribution anywhere: no `Co-Authored-By` trailers for Claude/Codex/any agent, no "Generated with" lines, no agent names in commit messages, PR bodies, or authorship metadata. This overrides any harness default.

## Execution modes

A Claude Code or Codex session opened directly by the user implements the
requested work itself. Use Tusker for task contracts, packets, proof, gates,
review, and lifecycle state; `tusker show <TASK-ID> --capsule` and
`tusker show <TASK-ID> --packet agent` are available for context.

Never start `tusker daemon run`, invoke `tusker automation dispatch`, or launch
nested `claude -p`/`codex exec` workers from an interactive agent session.
Logging or updating tasks is inert. Background execution belongs only to an
independently running resident daemon for projects whose automation setting is
already enabled. Interactive sessions may inspect or change that setting, but
they implement the current user's coding request themselves.

`tusker automation plan` is read-only and does not authorize dispatch. When
`TUSKER_ATTEMPT_ID` is present, this is a dispatched Tusker worker: follow the
claimed-run protocol, work only the claimed task, and do not spawn another
runner or daemon.

<!-- tusker:epic-index:begin -->
## Tusker

Before answering how or why, run `tusker docs find <2-4 keywords>` and read the hit before grepping code.

Use the `tusker` skill for tracked work. Project knowledge lives in `docs/system/`: map `docs/system/INDEX.md`, search `tusker docs find <terms>` (a weak hit prints the docs tree).

- Pick work with `tusker list --next`; read the whole ticket with `tusker show <TASK-ID>`, never through `head` or `tail`: its header counts the rows and checks, and it ends with `end of ticket` or a `+N lines` footer (neither means it was cut; rerun it).
- Run `tusker start <TASK-ID> --by agent:<you>` when you begin (status views show it as running). Implement it yourself and commit, then run `tusker done <TASK-ID> --by agent:<you>`. Run the checks yourself first; `done` reruns nothing, records them as passing at your HEAD, lists every acceptance row with its proof (an UNPROVEN row is not done) and closes the task (or sends it to review when a requirement has no proof). Never launch a daemon or a nested worker.
- Handing a task to a subagent: pass the task ID and have it run `tusker show <TASK-ID>` itself and read all of it; never paraphrase the ticket. A report is not the ticket: compare it with the rows `tusker show` prints before you accept the work.
- A person is needed only for credentials, OAuth or account access, payment, or a destructive external action: add a gate with `tusker new gate --blocks <TASK-ID>` and continue other work.
- Do not read `.tusker/events`, `_generated`, `attempts`, `evidence`, `Attachments`, raw logs, or full task files unless the task requires it.
- Put noisy logs in `.tusker/scratch/<TASK-ID>/`; `tusker gc` reclaims a task's scratch 7 days after it closes.
- Record concise Tusker/product friction with `tusker feedback add`; skip routine progress reports.
<!-- tusker:epic-index:end -->
