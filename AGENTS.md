# Working in Tusker

## Scope and context

Implement the requested outcome directly. Preserve existing user changes and
stay within the requested files and behavior. Read the source and documentation
needed for the task; a small edit does not require a repository-wide audit.

- Skill authoring: edit `skills/tusker/`, the canonical shipped package.
  `.agents/skills/tusker` and `.claude/skills/tusker` point to it.
- Repo knowledge: use an exact governing reference, or `tusker docs find <query>`
  to locate the relevant section. Current behavior lives in `docs/system/`;
  proposals and decisions live in `.tusker/specs/`.
- Tracked work: use the Tusker skill for contracts, dependencies, proof, gates,
  review, and lifecycle. A capsule answers status; implementation needs the
  complete task packet.

## Completion

For documentation or skill wording changes, edit the text and finish. Do not
run tests, builds, installations, or regenerate outputs unless requested.
For code changes, use the affected existing checks and fix failures caused by
the change; broaden verification only for an unresolved concern. Follow the
user's explicit testing instructions.

Continue routine authorized work without repeated permission requests. Pause
only work that depends on missing authority, a material decision, or an explicit
human gate. Report the completed result and any remaining blocker concisely.
Use `rtk` for noisy shell output when available.

## Tests

Every Go test run takes the host lock, so one run uses the machine at a time:
`lockf /tmp/tusker-go-test.lock env GOMAXPROCS=4 go test -p 2 <packages>`. The
make targets take it themselves. The default gate is `make test-fast` (`-short`)
plus the packages you touched; run `make test-full` only before a push or
release. A test that needs real git repos, subprocesses, daemons or waits
starts with `slowTest(t)`, which keeps it in `test-full` only.

## Execution modes

Interactive sessions implement the user's work themselves. Never start
`tusker daemon run`, invoke `tusker automation dispatch`, or launch nested
`codex exec`/`claude -p` workers. Recording tasks is inert; automation settings
change only within the user's request.

Background execution belongs to an independently running resident daemon with
project automation enabled. `tusker automation plan` is read-only. A worker
with `TUSKER_ATTEMPT_ID` follows its existing claim and works only that task;
it does not spawn another runner or daemon.

## Commit authorship

Commit as the configured Git user with local credentials. Never add AI
attribution: no agent co-author trailers, generated-by lines, or agent names in
commit messages, PR bodies, or authorship metadata.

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
