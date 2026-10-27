# Operate

Diagnose tracker state read-only before changing anything:

```sh
tusker show <TASK-ID>                    # status, owner, checks, open gates
tusker show <TASK-ID> --why              # first blocking cause and next action
tusker show <TASK-ID> --proof            # acceptance rows without a passing check
tusker show <TASK-ID> --closeout --json  # the gate and action a person owes
tusker check                             # vault, docs and decision-ledger health
tusker list docs --unbuilt               # decisions marked drift/partial and their owners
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

Never hand-edit status, Result cells, `owner` or `closed_*` fields to clear a
refusal, and never edit the runtime database. For a suspected Tusker defect,
save `tusker show <ID> --why --json --output <new-path>` and report the file.

## Documentation defects

Product knowledge lives under `docs/system/`; `.tusker/` holds tracker state
and thin pointers only. For a stale or misplaced document, route by subject
first (`tusker list docs --grep`), fix the owning document, and check:

```sh
tusker check --only docs --json
tusker check --fix
```

## Recovery boundary

Correct clearly requested state through ordinary lifecycle commands. Setup
repair is its own explicitly requested task, never a side effect of task
management. Tracker failure stays separate from implementation results; report
a Tusker defect rather than working around it in the task.
