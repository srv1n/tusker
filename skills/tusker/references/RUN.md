# Run a task

You implement the task yourself, in this session. Nothing runs in the
background: the daemon is disabled, and you never launch one or a nested
`claude -p`/`codex exec` worker.

## Loop

```sh
tusker show <TASK-ID> --capsule          # the contract: intent, acceptance, checks
tusker start <TASK-ID> --by agent:<you>  # optional: marks owned paths as yours
# edit, run the checks yourself, fix, commit
tusker done <TASK-ID> --by agent:<you>   # reruns the checks at HEAD, closes on pass
```

Read the acceptance, dependencies, owned paths and any `spec_refs` before
editing. Resolve routine implementation choices yourself. A conflict with a
settled decision goes back to the decision document, not into the code.

Refusals from `start` and `done`, and what to do:

| Message | Do |
|---|---|
| names an open gate | Stop this task, report the gate's action, work on something else |
| `depends on <ID>` | Finish the dependency first; `done A B` closes them in dependency order |
| `overlaps <ID>, owned by <owner>` | Pick another task or coordinate with that owner |
| `uncommitted changes in owned paths; commit first` | Commit, then rerun |
| `checks failed` | Read the tail and `.tusker/scratch/<ID>/check-N.log`; fix, commit, rerun |
| `owned paths changed while checks ran` | Commit the affected work and rerun; other lanes' files and commits never block |

## Reuse a central gate

For checks already passed at the current full HEAD, use `tusker done <IDs>
--by <actor> --check-evidence <json-file>`. The caller attests that each exact
command ran against that commit. Tusker checks the commit, exit status and
readable nonempty log, then records the actor, log path and SHA-256 in the
verification ledger. The task's owned paths must be committed; other lanes' uncommitted files
outside them do not block the import.
This is an attributed report, not independent execution or log authentication.

```json
{
  "commit": "<full HEAD SHA>",
  "checks": [
    {"command": "make gate", "exit": 0, "log": "<repo-relative or absolute log path>"}
  ]
}
```

Commands must match the task exactly. Unmatched checks still run. Stale commits,
failed/missing exit status and missing/empty logs refuse the import. Identical
checks across selected tasks run once per invocation while the source checkout
stays clean. Keep reusable logs outside disposable scratch.

## Verify the outcome

Choose checks that exercise the acceptance outcomes and their failure paths;
prefer existing tests. A skip, a zero-match `-run` filter, a source read or an
old log is not a pass. If a check is wrong, fix it with `tusker edit
<TASK-ID> --covers A1 --check "command: ..."` and say so; never weaken a
check to get through.

Label what a result proves: **local executed** proves this checkout and
environment; **installed** proves the identified installed build; **source**
proves only what was read. None proves remote or provider behavior you did not
observe. For checks that touch shared state or external services, settle
prerequisites and cleanup first; a task grants no access or spending.

## People

A person is needed only for what an agent cannot do: credentials, OAuth or
account access, payment, or a destructive external action. Create a gate and
move on:

```sh
tusker new gate --blocks <TASK-ID> --kind auth --owner human:<name> \
  --action "Add the API key to the keychain" --verification "key present" \
  --why-agent-cannot "only the owner holds the account" --by agent:<you>
```

Satisfy or waive a human gate only on that human's explicit instruction and
attribute it (`tusker edit <GATE-ID> --status satisfied --evidence <text> --by
human:<name>`). Screenshots and performance reports are evidence, not approval
gates.
