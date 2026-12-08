# Tusker — agent bootstrap

Map: `docs/system/INDEX.md`. Search: `tusker docs find <terms>`. Current behaviour lives in
`docs/system/` (proposals and decisions in `docs/system/proposals` and `docs/system/decisions`;
older specs in `.tusker/specs/`).

## Ownership
- The shipped skill is `skills/tusker/`; `.agents/skills/tusker` and `.claude/skills/tusker` link to it.
- Managed instruction blocks in other repos come from the generator here (`tusker install`): change the
  generator, then reinstall; never hand-edit a block's content.

## Builds and tests
- Every Go test run takes the host lock (one run per machine at a time):
  `lockf /tmp/tusker-go-test.lock env GOMAXPROCS=4 go test -p 2 <packages>`; Make targets take it
  themselves. Default gate: `make test-fast` (`-short`) plus the packages you touched;
  `make test-full` only before a push or release.
- A test that needs real git repos, subprocesses, daemons or waits starts with `slowTest(t)`, which
  keeps it in `test-full` only.
- `dist/tusker` is the live binary on PATH for every repo on this Mac. Rebuild it beside and swap:
  `V=$(git describe --tags --always) && go build -trimpath -ldflags "-s -w -X main.buildVersion=$V"
  -o dist/tusker.new ./cmd/tusker && mv dist/tusker.new dist/tusker`.
- Documentation and skill wording changes: edit the text and finish; no tests or regeneration
  unless asked.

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
