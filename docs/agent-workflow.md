---
title: "Agent workflow"
read_when: "Checking how agent sessions must behave, including refusals and proof expectations."
skip_when: "You need task lifecycle commands or gate details; read the current Tusker system chapters instead."
---

# Agent workflow

This repository has two execution modes.

## Interactive work

A session that a user opens does the requested work itself.

1. Read the task contract and routed project canon.
2. Check the current workspace and ownership.
3. Make the smallest complete change.
4. Run the checks yourself, commit, then run `tusker done <TASK-ID> --by <you>`.
   It reruns nothing: it records the checks as passing at your HEAD and closes
   the task, or sends it to review when a requirement has no proof.

Never start `tusker daemon run`, dispatch automation, or start a nested
command-line agent from an interactive session.

## Automated work

Background runs are disabled. A process with `TUSKER_ATTEMPT_ID` works only on
its claimed task and workspace and does not start another runner.

## Refusals

Keep a typed refusal visible. Do not turn a dependency, gate, owner conflict,
workspace conflict, disabled project, or daemon failure into a generic waiting
state.

## Proof

Map each check to acceptance row IDs. State the command and the result. Keep
large logs in task scratch. Do not treat a packet, process exit, or model claim
as proof.

## Sources

- `AGENTS.md`
- `CLAUDE.md`
- `.tusker/WORKFLOW.md`
- `cmd/tusker/lifecycle_thin.go`
