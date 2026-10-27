# Task handoff

Use this when writing a task another agent will implement cold. One bounded
outcome is one task. The author owns discovery and settled design; the
implementer owns execution inside it.

| Work level | Choose for |
|---|---|
| Light | A bounded change with settled interfaces and a prescribed check. |
| Standard | Ordinary cross-file implementation or integration. |
| Demanding | Technical ambiguity, shared-state races, security, or recovery design. |

Choose the level by the judgment that remains, not by ticket length. If a
person must supply credentials, account access or a decision only they can
make, add a gate; that is an execution condition, not a task. Unsettled
product decisions go back to planning.

## Steps

1. **Inspect first.** Read the current source flow and callers and any
   governing spec section. Verify that named paths, functions and types exist
   today; label anything proposed rather than verified.
2. **Write one complete contract** in the body: the problem, the change and
   why, verified source seams, settled decisions versus proposals, edge and
   failure cases, ownership, and acceptance IDs each mapped to an exact check.
   There is no word quota; a reader judges completeness.
3. **Add only meaningful metadata:** `dependencies`, `owned_paths`,
   `generated_outputs`, `spec_refs` (every ref must resolve). Omit priority,
   size and risk unless they carry information.
4. **Read it back cold** with `tusker show <ID> --capsule`. A body that names no
   verified seam, no exact check or no failure case is not ready.

## Example

```sh
tusker new task --title "Fix retry backoff" --work-level light --owned-paths cmd/worker/retry.go --body-file - <<'EOF'
## Intent

`cmd/worker/retry.go:nextDelay` caps backoff at 5s; raise the cap to 30s so
providers stop rate-limiting the queue.

## Acceptance

| ID | Outcome | Proof |
| --- | --- | --- |
| A1 | The fourth retry waits at least 30s. | Verification A1 |

## Verification

| Covers | Check | Result | Notes |
| --- | --- | --- | --- |
| A1 | command: go test ./cmd/worker -run Retry -count=1 | pending | |
EOF
```

Each Verification Check starts with `command:` (run by `done`) or
`manual proof:` (a named human observation). Dependencies run from dependent
to dependency: `--dependencies TSK-T-0001:hard` on B means B needs
TSK-T-0001 done first.

## Many tasks at once

`tusker new wave --file <request.yaml> --request-key <key>` creates a whole
graph in one transaction. Cycles and missing keys are refused at creation. A
wave groups tasks; it does not run them.

## Substantial DAG example

```yaml
schema: tusker.wave-authoring/v1
request_key: sched-wave-v1
epic: SCH          # optional; members get SCH-T- IDs instead of TSK-T-
title: Scheduler split
outcome: Split frontier queueing out of the poll loop.
shared_context: |
  `queueFrontier` is the only queue seam.
tasks:
  - key: frontier-helper
    title: Extract frontier queue helper
    work_level: standard
    owned_paths: [cmd/sched/frontier.go]
    body: |
      ## Intent
      Extract `queueFrontier` from `cmd/sched/loop.go` into
      `cmd/sched/frontier.go`.
      ## Acceptance
      | ID | Outcome | Proof |
      | --- | --- | --- |
      | A1 | Helper queues only ready members. | Verification A1 |
      ## Verification
      | Covers | Check | Result | Notes |
      | --- | --- | --- | --- |
      | A1 | command: go test ./cmd/sched -run TestFrontier -count=1 | pending | |
  - key: loop-wiring
    title: Call the frontier helper from the poll loop
    work_level: standard
    owned_paths: [cmd/sched/loop.go]
    dependencies:
      - task: frontier-helper
        kind: hard
    body: |
      ## Intent
      Call `queueFrontier` once per poll.
      ...
```

## Cold-reader questions

For each critical acceptance item, ask what plausible wrong implementation
the check would reject. Derive expectations from the agreed contract, not
from the implementation. For integration work, name the caller, the receiver
and the promised interface; a queued job proves admission, not execution.
For reuse, authorization or recovery work, give concrete changed-input,
invalid-input or interleaving cases with the expected and forbidden results.
