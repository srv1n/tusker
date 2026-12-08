<p align="center"><img src="docs/media/tusker-icon.png" width="96" alt="Tusker icon"></p>

<h1 align="center">Tusker</h1>

<p align="center"><b>A to-do list for coding agents that lives in your Git repo.</b><br>
Tasks, waves, checks and docs as plain Markdown, shared by every agent and every person.</p>

<p align="center"><a href="#set-it-up">Set it up</a> · <a href="#waves-not-a-folder-of-tickets">Waves</a> · <a href="#tasks">Tasks</a> · <a href="#docs-agents-can-navigate">Docs</a> · <a href="INSTALL.md">Install</a></p>

> Plan with your agent. Tusker turns the plan into tasks, puts them in order, and
> only counts a task as done when its checks pass. Any agent, in any session,
> picks up where the last one stopped.

![How Tusker works](docs/media/overview.png)

*Early days: used daily to build Tusker itself, still changing week to week.*

## Set it up

Paste into Claude Code or Codex:

> Install Tusker for this project by following
> https://github.com/srv1n/tusker/blob/main/INSTALL.md

Plan a feature as you normally would (asking the agent to grill you works well), then finish with:

> Write detailed Tusker tasks for the whole spec, organize them in waves, and
> start the work. It only counts as done when every task is done.

To remove it:

> Remove Tusker by following the uninstall steps in
> https://github.com/srv1n/tusker/blob/main/INSTALL.md. Show me what will be
> deleted before deleting anything.

## Why

- **Plans live in the chat.** An agent's to-do list belongs to the conversation. When a long chat gets shortened or a new one starts, the list can go with it.
- **Each tool keeps its own notes.** Plans and memory sit in each agent's own folder. Use two agents and neither sees what the other decided.
- **"Done" is a claim.** Nothing records what was actually checked.

![One shared plan instead of one per agent](docs/media/why.png)

> Tusker started much bigger: background runs, automatic reviews, picking a model
> per task. Agents now do a lot of that themselves. What kept earning its place is
> the simple part: tasks with clear checks, in order, next to the code.

## Waves, not a folder of tickets

![Plain Markdown tickets compared with a Tusker wave](docs/media/waves.png)

- `tusker list --next` gives the next task that's ready to start.
- Tasks that don't depend on each other run side by side. The rest wait.
- `tusker start` shows who has which task, and flags two tasks touching the same files.
- Finishing a task opens up the ones waiting on it.
- Waves can wait on other waves. An epic groups several.

## Tasks

![A task file](docs/media/task.png)

- One Markdown file: the goal, what "finished" means, and how each point is checked.
- A check can be a test, screenshots, a timing, or a written decision.
- It lists what it waits for and which pages to read first.

## Checks and gates

![How a task gets finished](docs/media/finish.png)

- `tusker done` records which checks passed, at which commit.
- Checks that need a person's eye, like screenshots, send the task to review.
- A **gate** is a step only a person can do: a login, a password, a payment, deleting something outside the repo. That task waits for you. The rest keep going.

## Docs agents can navigate

![A doc page header and the pages an agent reads for one job](docs/media/docs.png)

- Every page opens with a short header: `read_when`, `skip_when`, `describes`, `last_verified`.
- Agents read headers first and open only what fits the job.
- Laid out like a skill: `SKILL.md`, then an `INDEX.md` per area, then pages, specs and decisions.
- `tusker skill route "<job>"` lists the pages to read for a job.
- Pages link with `[[links]]`. A page is flagged as stale when the code it describes changes after it was last checked.

## What gets recorded

- Who created each task, who changed it, and when
- The spec it came from and the files it touches
- Which checks passed, at which commit, reported by whom
- Who reviewed it, if it needed review
- Decisions, as their own files
- Agents' notes on what slowed them down (`tusker feedback add`)

It's all in Git, so `git log` is the full history.

## A command line built for agents

```
$ tusker help work
work: do a task yourself: start, done (checks close it), review, stop
  tusker start    Mark a task as yours before you work on it.
  tusker done     Record finished work; the task closes at your HEAD.
  tusker review   Record a reviewer's verdict on a task.
  tusker stop     Stop work without finishing: release, fail, or cancel a task; pause a wave.
```

- One line per command, so agents find the right one with a text search.
- Every command has "use when" and "avoid" lines, like the docs.
- Writes the headers and IDs, so agents don't hand-craft the format.
- JSON output. An edit based on an old copy is refused, and the agent is told to re-read.

## What's optional

![The core and the optional layer](docs/media/layers.png)

- **Needed:** the files in your repo, the `tusker` command, the Tusker skill.
- **Optional:** a background runner that hands ready tasks to agents on your existing Claude Code and Codex logins (being rebuilt, off for now), a web page (`tusker serve`), and a Mac app with Spotlight search.
- We expect the optional layer to matter less as agents get better. The files are the part meant to last.

## Where the files live

```
.tusker/
  SKILL.md          front page for your project's docs
  knowledge/        docs and decisions, an index per area
  work/
    tasks/          one file per task
    waves/          tasks grouped and put in order
    epics/          bigger features made of several waves
    gates/          things waiting on you
```

## Install by hand

macOS or Linux. Full steps, building from source, updating and removal: [INSTALL.md](INSTALL.md).

```sh
curl -fsSL https://raw.githubusercontent.com/srv1n/tusker/main/scripts/install.sh | sh -s -- --claude-user --codex-user
cd /path/to/your/project && tusker init --yes
```

Releases are built by GitHub Actions from a tagged commit, with checksums and a
[build attestation](https://github.com/srv1n/tusker/attestations).

## More

[How the parts fit](docs/system/00-overview.md) · [Tasks and checks](docs/system/tasks-and-proof.md) · [Docs and knowledge](docs/system/knowledge-and-feedback.md) · [Every command](docs/system/cli.md) · [Background runs](docs/system/orchestration.md) · [Agents and models](docs/system/runners-and-acp.md) · [Working on Tusker](docs/development.md)

[MIT license](LICENSE)
