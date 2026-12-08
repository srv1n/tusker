# Run a task

You implement the task yourself, in this session. Nothing runs in the
background: the daemon is disabled, and you never launch one or a nested
`claude -p`/`codex exec` worker.

## Loop

```sh
tusker show <TASK-ID>                    # the whole ticket; read all of it
tusker start <TASK-ID> --by agent:<you>  # optional: shows others the task is yours
# edit, run the checks yourself (here, on a build box, or in a central gate), commit
tusker done <TASK-ID> --by agent:<you> [--log <path>]   # records it; reruns nothing
```

Read the acceptance, dependencies, owned paths and any `spec_refs` before
editing. Resolve routine implementation choices yourself. A conflict with a
settled decision goes back to the decision document, not into the code.

A subagent gets the task ID and runs `tusker show <ID>` itself; never paraphrase a
ticket to it, and check its report against the rows before accepting the work.

`done` trusts you. It runs no checks: every `command:` row is recorded as
passing, reported by you at the HEAD of the checkout you run it from (a linked
worktree counts). `--log` names where your passing run is kept, such as a
build-box log or a gate log. So only run `done` after the checks really passed;
a failing check is fixed, not reported. It prints each acceptance row as `pass`
or `UNPROVEN`: compare that list with what you built.

`start` and `done` never refuse live work. An open gate, an unfinished
dependency, overlapping owners and uncommitted files print as `note:` lines;
read them and decide.

One thing keeps a task out of done: a requirement that nothing proves. If an
acceptance ID has no `command:` row and no passing row (for example a pending
`manual proof:`), the task lands in **review** with `review: needs proof for
A2 (...)`. Record the proof with `tusker edit <ID> --verify
"A2|manual proof: ...|pass|<where it is>"` and run `done` again, or leave it
for a reviewer, who passes it with `tusker review <ID> --verdict pass`.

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
