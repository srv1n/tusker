# Tusker

Tusker is a task tracker for coding agents. It keeps specs, tasks and their
acceptance checks as Markdown in your Git repository. Agents such as Claude
Code and Codex pick up a task, do the work, and the task closes only when its
checks pass.

> **Status:** early and changing. It is used daily to build itself.
> Expect breaking changes.

<!-- VIDEO: replace the poster link below once the overview video is uploaded
     (drag docs/media/tusker-overview.mp4 into a GitHub issue or release to get
     a user-attachments URL, then link the poster to it). -->
[![Tusker overview video (80 seconds)](docs/media/tusker-overview-poster.png)](docs/media/tusker-overview.mp4)

## Why

Coding agents write good code. They also make decisions you did not ask for.
The gap is usually intent, not code quality.

Tusker moves your effort to the parts an agent cannot guess: what to build,
and how to tell that it is right. You write that down once. Agents read it,
do the work, and prove it with checks you chose.

## How it works

![How a task moves through Tusker](docs/media/how-it-works.svg)

1. **Spec.** You and a planning agent (the architect) write down what you want
   and the trade-offs that matter.
2. **Tasks.** The spec becomes tasks. Each task states the result and the
   commands that prove it, such as `go test ./...`.
3. **Waves.** Related tasks form a wave, a small dependency graph (DAG).
   Independent tasks can run in parallel. Waves can depend on other waves.
4. **Work.** A coding agent takes a task, changes the code and commits.
5. **Checks.** `tusker done` runs the task's checks. If they pass, the task
   closes. If they fail, the agent gets the output and tries again.
6. **Gates.** A person is needed only where an agent cannot act: credentials,
   OAuth access, payment, or a destructive action outside the repo. Tusker
   records that as a gate that blocks the task until it is cleared.

## Where it sits

![Tusker sits between your plan and the agent harnesses](docs/media/where-it-sits.svg)

Tusker is a meta-harness. It does not call models or run tool calls itself.
Harnesses such as Claude Code and Codex do that. Tusker holds the plan and the
definition of done, and checks the result.

It has three parts:

- **Specs and docs.** Markdown with `read_when` / `skip_when` front matter, so an
  agent finds the right page in a few steps instead of searching the whole
  repo. This follows the progressive-disclosure pattern of Agent Skills.
- **Task tracking.** Task contracts with acceptance and verification tables.
  The CLI writes the boilerplate, so agents do not spend tokens on it.
- **Orchestration.** Profiles pick the harness, model, effort and sandbox for
  each task and each review. Background dispatch is being rebuilt; today
  agents run Tusker from an interactive session.

## A task

A task is one Markdown file in `.tusker/work/tasks/`:

```markdown
## Intent
Decide whether passing checks still match the code by asking git when the
proof is used, instead of hashing every file on each pass.

## Acceptance
| ID | Outcome                                                   | Proof           |
| -- | --------------------------------------------------------- | --------------- |
| A1 | A later commit or uncommitted edit makes the proof stale. | Verification A1 |

## Verification
| Covers | Check                                                            |
| ------ | ---------------------------------------------------------------- |
| A1     | command: go test ./cmd/tusker -run TestProofMaterialUsesGit -count=1 |
```

## Quick start

Requirements: Go and Bun 1.3.14.

```sh
git clone https://github.com/srv1n/tusker && cd tusker
make install            # CLI and agent skills for Claude Code and Codex

cd /path/to/your/repo
tusker init --yes       # creates .tusker/ in this repo
```

The agent loop:

```sh
tusker list --next                        # pick the next ready task
tusker show <TASK-ID> --capsule           # read its contract
tusker start <TASK-ID> --by agent:claude  # mark it as yours
# ... change code, commit ...
tusker done <TASK-ID> --by agent:claude   # run the checks; close on pass
```

<!-- VIDEO: short screen recording of the agent loop above in a real repo
     (list --next, show, done with one failing then passing check). -->
_Screen recording of the agent loop: coming soon._

<!-- VIDEO: short screen recording of the Serve web UI (tusker serve) showing a
     wave and its tasks. -->
_Screen recording of the web UI: coming soon._

## Related work

Tusker is close in spirit to [beads](https://github.com/steveyegge/beads)
(an issue tracker built for agents) and OpenAI's Symphony (orchestration of
coding agents). It borrows ideas from both. The main difference is the focus on
acceptance checks that close the task, and on keeping the spec next to the code.

## More

- [System overview](docs/system/00-overview.md): how the parts fit, and where each fact lives in the code.
- [CLI reference](docs/system/cli.md)
- [Development](docs/development.md): build, test, macOS app, and resetting tracker state.

## License

[MIT](LICENSE)
