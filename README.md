# Tusker

Tusker is a to-do list for coding agents that lives in your Git repo.

You use it to write down what you want built, break that into small tasks, put
the tasks in order, and say how each one will be checked. Agents such as Claude
Code and Codex read that plan, do the tasks, and run the checks. Everything is
plain Markdown in your repo, so the plan is still there when a chat ends, and
the next agent starts where the last one stopped.

> **Early days.** Tusker is used every day to build Tusker itself, and it still
> changes from week to week.

![How Tusker works: talk it through, write it down, split into tasks, do the work, check it](docs/media/overview.png)

## The problem

If you've built anything sizeable with a coding agent, some of this will sound
familiar:

- You spend an hour explaining what you want. The chat ends or gets squashed to
  save space, and the next session has forgotten all of it.
- The agent says it's finished. A day later you find out half of it doesn't
  work.
- You run two or three agents at once and lose track of who is doing what, and
  what has to wait for what.
- The agent makes a call you never asked for, because nothing written down
  told it otherwise.

Tusker's answer is to write things down in the repo, where every agent and
every person can read them: what you decided, what's left to do, in what order,
and how to tell when each piece is done.

## The pieces

### Notes and decisions

While you and your agent work out what to build, the agent writes down what you
settle on: how the feature should behave, what's out of scope, and why you
picked one approach over another. These notes live in the repo next to the
code.

A project collects a lot of notes, and an agent can't read them all for every
job. So each page starts with one line that says when it's worth reading. The
agent reads those lines first and opens only the pages that matter for the task
in front of it.

![An agent with a sign-out bug reads the index, the sign-in notes and the 30-day session decision, and skips the rest](docs/media/knowledge.png)

### Tasks

A task is one Markdown file. It says what you want in plain words, lists what
"finished" means as separate points, and says how each point gets checked: a
test, screenshots, a timing, or a written decision. It also says which tasks
must finish first and which notes to read.

That's enough for an agent that has never seen your project to do the job and
show that it did.

![A task to let people reset a forgotten password, with a goal, three checkable points, what it waits for, and what to read first](docs/media/task.png)

### Waves

A wave is a batch of tasks in the right order. Some tasks have to wait: there's
no point building the sign-in screen before the API exists. Others don't depend
on each other, so two agents can work on them at the same time. Tusker works out
which tasks are ready to start, and when one finishes, the tasks waiting on it
open up.

Waves can wait on other waves, and a bigger feature (Tusker calls it an *epic*)
can hold several waves.

![A sign-in wave: database tables and API design are finished, server code and the sign-in screen are being built at the same time, and a full sign-in test waits for both](docs/media/wave.png)

### Checks, and the few things only you can do

An agent saying "done" doesn't finish a task. The agent runs the checks the task
asked for, and the result is saved with the task against that commit. If a
check fails, the agent reads the error and fixes it.

Some steps need a person: signing in to a service, typing a password, paying
for something, or deleting something outside the repo. Tusker calls this a
*gate*. It parks that one task and lists it for you, and everything else keeps
moving.

![A task is finished when its checks pass; failures go back to the agent; steps that need a person are parked for you](docs/media/finish.png)

## What a normal day looks like

1. Open Claude Code or Codex in your repo and say something like *"Use Tusker
   to plan password reset. Ask me what you need to know."*
2. Answer its questions. It writes the notes, the tasks and the wave.
3. Read what it wrote and fix anything that's wrong. This is the part that
   matters most: you're deciding what "finished" means before any code exists.
4. Say *"Work the next ready task."* The agent picks one, does it, runs the
   checks and marks it finished.
5. Repeat, or open a second session on another ready task.

When you come back tomorrow, in a fresh chat, the plan and its progress are
still there.

### Running tasks in the background

Tusker can also hand ready tasks to agents by itself, using the Claude Code and
Codex logins you already have. You decide which agent and model handles easy,
normal and hard work, so simple jobs go to a cheaper model. This part is being
rebuilt and is switched off for now. Today you run tasks from your own agent
session, as above.

## Seeing your work

Run `tusker serve` for a page in your browser where you can read and edit tasks,
waves and notes. Diagrams in your notes are drawn for you, and `[[links]]`
between notes work the way they do in Obsidian. On a Mac, the Tusker app does
the same in a window and adds Spotlight search for your tasks.

## Where the files live

Everything sits in a `.tusker/` folder in your repo, so it shows up in Git
history and pull requests like any other change:

```
.tusker/
  knowledge/        notes and decisions about your project
  work/
    tasks/          one file per task
    waves/          tasks grouped and put in order
    epics/          bigger features made of several waves
    gates/          things waiting on you
```

## Try it

You need Go and Bun 1.3.14.

```sh
git clone https://github.com/srv1n/tusker && cd tusker
make install         # the tusker command, the agent skills, and the Mac app on macOS

cd /path/to/your/project
tusker init --yes    # adds the .tusker/ folder
```

Then open your coding agent in that project and give it one small feature:

> Use Tusker to plan [the feature]. Ask me what you need to know, write down
> what we decide, and make tasks with checks. Don't start building yet.

Read the plan, change what's wrong, then ask it to work the first ready task.

## Commands you'll see

Your agent runs these for you, but it helps to know them:

| Command | What it does |
| --- | --- |
| `tusker list --next` | Show the next task that's ready to start |
| `tusker show <ID>` | Show a task, wave or note |
| `tusker start <ID>` | Mark a task as taken |
| `tusker done <ID>` | Record a task as finished |
| `tusker new gate --blocks <ID>` | Park a task until a person does something |
| `tusker help` | Every command, one line each |

## More

- [How the parts fit together](docs/system/00-overview.md)
- [Tasks and checks in detail](docs/system/tasks-and-proof.md)
- [Running tasks in the background](docs/system/orchestration.md)
- [Setting up agents and models](docs/system/runners-and-acp.md)
- [Every command](docs/system/cli.md)
- [Working on Tusker itself](docs/development.md)

## License

[MIT](LICENSE)
