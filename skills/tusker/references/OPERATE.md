# Operate

Diagnose tracker state read-only before changing anything:

```sh
tusker show <TASK-ID>                    # status, owner, checks, open gates
tusker show <TASK-ID> --why              # first blocking cause and next action
tusker show <TASK-ID> --proof            # acceptance rows without a passing check
tusker show <TASK-ID> --closeout --json  # the gate and action a person owes
tusker check                             # vault, docs and decision-ledger health
tusker docs status --unbuilt              # decisions marked drift/partial and their owners
```

The smallest command that names the task, its status, the open gate or the
failing check wins.

| Symptom | Fix |
|---|---|
| `done` refuses | Follow the refusal table in `RUN.md` |
| A task shows an `owner` nobody is using | `tusker stop <TASK-ID> --by <you>` releases it; say whose it was |
| Work was finished without `start` | Commit, then `tusker done --since <ref> --by <you>` |
| `DECISION_UNBUILT_UNOWNED` | Create a task whose `--spec-refs` names the decision, or set its `code_conformance` to `matches`/`not_applicable` after checking the code |
| A gate is satisfied in fact but still open | Report it; only its owner closes it |
| `daemon`, `--background` or a `W-` start refuses | Background runs are disabled; do the work in this session |
| A task is missing from `list`, `now` or a wave | Dormant (open, untouched 14+ days): `--dormant` lists them; any write wakes one. Archived (closed 30+ days, under `.tusker/archive/`): `tusker list --archived`; `tusker show <ID>` still reads it |
| `edit` refused on a branch | The repo is in team mode: switch to the control branch, or pass `--local` |

## Shelving and tidying

Told to tidy a repo, run `tusker tidy` and follow the brief it prints. Decide
each open task from `tusker list --stale --json` (idle days, open dependents,
commits naming the ID):

- Delivered: `tusker stop <IDs> --cancel --reason "Delivered: <sha>"`.
- Replaced or obsolete: `--reason "Superseded by <ID>: ..."` or `"Obsolete: ..."`.
  Open dependents are detached and printed; `--dependents discard` cancels them.
- Still wanted, not now: `tusker park <IDs> --reason "<why it waits>"`.
- Unsure: leave it and list it in your report.

`tusker archive` moves work closed 30+ days ago to
`.tusker/archive/<YYYY-MM>/`; IDs are never reused. To delete cancelled tasks
for good, run `tusker purge --dry-run`, then `tusker purge --by <you> --commit`
(`--older-than <days>`): it cascades through waves, gates, escalations and
dependency links, never touches an open gate on a live task, and fails
without committing if validation breaks. Never delete task files by hand.
`stop`, `park`, `archive` and `purge` print every file they changed, waves
and gates included; `--commit` commits exactly those.

Never hand-edit status, Result cells, `owner` or `closed_*` fields to clear a
refusal, and never edit the runtime database. For a suspected Tusker defect,
save `tusker show <ID> --why --json --output <new-path>` and report the file.

## Documentation defects

Product knowledge lives under `docs/system/`; `.tusker/` holds tracker state
and thin pointers only. For a stale or misplaced document, route by subject
first (`tusker docs find`), fix the owning document, and check:

```sh
tusker check --only docs --json
tusker check --fix
```

## Recovery boundary

Correct clearly requested state through ordinary lifecycle commands. Setup
repair is its own explicitly requested task, never a side effect of task
management. Tracker failure stays separate from implementation results; report
a Tusker defect rather than working around it in the task.
