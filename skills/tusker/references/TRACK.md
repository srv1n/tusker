# Track

Read a task with `tusker show <TASK-ID> --capsule`; its body is the contract. Read only
the source and documentation it needs.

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

Owned paths keep parallel sessions apart: `start` refuses a task whose paths
overlap one someone else holds. Hard dependencies must be done before a task
closes.

## Implement and finish

```sh
tusker start <TASK-ID> --by <agent>
tusker done <TASK-ID> --by <agent>
tusker done --since <ref> --by <agent>
```

`done` runs each distinct check once at HEAD with your environment. All pass:
the task closes. A failure prints the tail and the log path; fix, commit, and
rerun. Only the task's owned paths must be committed; a run during which they
change records nothing. Other lanes' uncommitted files and commits never block.
Reuse a central gate with `--check-evidence <json>` as described in `RUN.md`. Record results through execution or explicit evidence import; never edit a
Result cell or status by hand to clear a refusal.

`tusker stop <TASK-ID> --by <agent> [--failed]` releases a task you will not
finish; `--failed` sends it to rework. `tusker review <TASK-ID> --verdict
changes_requested --summary <text>` sends finished work back with a reason.
