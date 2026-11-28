---
title: "Tusker Cheat Sheet"
type: note
created_at: "{{date}}"
updated_at: "{{date}}"
tags: [cheatsheet]
---

# Tusker Cheat Sheet

## Task flow

```text
backlog -> ready -> done        (tusker done: records your passing checks at HEAD)
             ^       |
             |       v
           rework <--+          (tusker review --verdict changes_requested)

any nonterminal state -> cancelled | superseded
```

`tusker start` only records an `owner`; it does not change status. A task an
agent can pick up has status `ready` or `rework`, no `owner`, no open blocking
gate, and every hard dependency done.

## Human-wait stop

A person is needed only for credentials, OAuth or account access, payment, or
a destructive external action. That is a gate (`tusker new gate --blocks
<TASK-ID>`). A task carrying `agent_action: stop_until_human_response` gets no
more agent tool work until the person answers.

## Common commands

```bash
tusker list
tusker list tasks --grep "<term>"
tusker show <TASK-ID> --capsule
tusker edit <TASK-ID> --covers A1 --check "command: <check>" --result pending
tusker start <TASK-ID> --by <you>
tusker done <TASK-ID> --by <you>
tusker list docs --unbuilt
tusker check
```

## What to read

- `references/TRACK.md` for task creation, lifecycle, proof, and gates.
- `references/KNOWLEDGE.md` for repo knowledge reads and writes.
- `references/RUN.md` for implementing and verifying a task.
- `references/OPERATE.md` for refusals and tracker diagnosis.
