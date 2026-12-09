# Track

Read the whole ticket with `tusker show <TASK-ID>`: header, acceptance, checks,
owned paths, dependencies, Intent, then notes. Do not cut it with `head`; a long
body already ends with `+N lines: tusker show <ID> --section <heading>`. Read
only the source and documentation it needs.

## Author tasks

One bounded outcome is one task. Set `work_level` (`light`, `standard`,
`demanding`) by how much judgment the work still needs. For a task another
agent will implement cold, read `HANDOFF.md` first.

```sh
tusker new task --title <title> --work-level <level> --body-file <path|-> [--owned-paths <csv>] [--generated-outputs <csv>] [--dependencies <ID>:hard,...] [--spec-refs <path>]
tusker edit <TASK-ID> [--body-file ...] [--title ...] --by <actor>
tusker new wave <TASK-ID>... --outcome <text>
```

The body has an Acceptance table (one row per observable outcome) and a
Verification table whose Check cells read `command: <shell command>`; Covers
lists the acceptance IDs a check proves. Choose the smallest checks covering
acceptance. Add one with `tusker edit <TASK-ID> --covers A1 --check
"command: go test ./pkg" --result pending`; escape `|` as `\|`. A task that builds a
decision names it in `--spec-refs`.

Each acceptance row gets a check that exercises the behaviour: a test or Make
target that would fail if the feature broke, or a query with an expected
result. Not proof: grepping a log or doc you wrote, `test -f`/`ls`, `echo`/
`true`, `|| true`, or a test marked ignore. If a row truly needs a manual or
remote run, write `manual proof: <what to run and expect>`; the verifier judges it.
`new` and `edit` warn (never refuse) on hollow checks and on tasks over ~80
body lines or ~8 acceptance rows: split those.

Owned paths show who is working where: `start` notes a task whose paths
overlap one someone else holds. Hard dependencies order the work; `done` notes
an unfinished one but does not refuse.

## Implement and finish

```sh
tusker start <TASK-ID> --by <agent>
tusker done <TASK-ID> --by <agent>
tusker done --since <ref> --by <agent>
```

`done` reruns nothing. Run the checks yourself first; `done` then records each
`command:` row as passing, reported by you at your checkout's HEAD, with
`--log <path>` naming where the run is kept. A requirement no command row or
passing row proves sends the task to review instead, naming it. Other lanes'
files, open gates and dependencies are printed as notes and never block. Record
manual proof with `tusker edit <ID> --verify`; never edit a Result cell or
status by hand.

`tusker stop <TASK-ID> --by <agent> [--failed]` releases a task you will not
finish; `--failed` sends it to rework. `tusker stop <IDs> --cancel --reason
<evidence>` cancels work delivered elsewhere or replaced (dependents detach);
`tusker park <IDs> --reason <why>` shelves wanted work (`unpark` resumes).
Shelving, archiving, `tusker purge` (deletes cancelled tasks) and `tusker tidy`: `OPERATE.md`. `tusker review <TASK-ID> --verdict
changes_requested --summary <text>` sends finished work back with a reason.
