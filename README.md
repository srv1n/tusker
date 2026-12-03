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

## Why it exists

Coding agents are good, and getting better fast. A few things still get in the
way once a project gets bigger than one chat:

- **Plans live inside the chat.** Agents keep a to-do list while they work,
  but it belongs to that conversation. When a long chat is shortened to make
  room, or a new session starts, the list and the reasons behind it can be
  lost.
- **Each tool keeps its own notes.** Every agent saves its plans and memory in
  its own folder, often outside the project. Use more than one agent and none
  of them can see what the others decided. You can't easily see it either.
- **"Done" is a claim.** An agent saying it finished doesn't tell you what was
  checked.

Tusker puts that information in one place every agent and every person can
read: the repo.

![Without Tusker each agent keeps a private plan; with Tusker every agent and you share one plan in the repo](docs/media/why.png)

It started out much bigger. Early versions ran agents in the background,
reviewed their work, and sent each task to a cheaper or stronger model. Agents
have since learned to do a lot of that on their own. What kept proving useful
is the simple part: tasks written down with clear checks, in a sensible order,
next to the code. That is the core of Tusker now. The rest is optional.

## The pieces

### Documentation

While you and your agent work out what to build, the agent writes down what you
settle on: how the feature should behave, what's out of scope, and why you
picked one approach over another. These pages live in the repo next to the
code.

Every page starts with a short header. Two lines matter most: **read when**
says which jobs need this page, and **skip when** says which don't. An agent
reads the headers first and opens only the pages that fit its task, instead of
reading the whole folder or guessing.

The pages are arranged the way an agent skill is: a short front page that says
what's here, an index for each area listing every page with its "read when"
line, then the pages themselves. Specs (what to build) and decisions (why we
chose this) are pages too, and pages link to each other with `[[links]]`.

A page can also name the code it describes. When that code changes after the
page was last checked, Tusker flags the page as out of date, so the docs don't
quietly drift away from the code.

![A doc page with read_when, skip_when, describes and last_verified in its header, and the front page, index and detail pages arranged like a skill](docs/media/docs.png)

Here's what that looks like for one job:

![An agent with a sign-out bug reads the index, the sign-in page and the 30-day session decision, and skips the rest](docs/media/knowledge.png)

### Tasks

A task is one Markdown file. It says what you want in plain words, lists what
"finished" means as separate points, and says how each point gets checked: a
test, screenshots, a timing, or a written decision. It also says which tasks
must finish first and which pages to read.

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
asked for, and the result is saved with the task, against that commit. If a
check fails, the agent reads the error and fixes it. Checks that need a
person's eye, like screenshots, send the task to review instead of closing it.

Some steps need a person: signing in to a service, typing a password, paying
for something, or deleting something outside the repo. Tusker calls this a
*gate*. It parks that one task and lists it for you, and everything else keeps
moving.

![A task is finished when its checks pass; failures go back to the agent; steps that need a person are parked for you](docs/media/finish.png)

### What gets recorded

Because everything is a file in Git, the history is just Git history. On top of
that, each task records:

- who created it, who last changed it, and when
- the spec it came from and the files it's expected to touch
- which checks passed, at which commit, and who reported them
- who reviewed it, if it needed review

Decisions get their own files, so the reason for a choice outlives the chat it
was made in. Agents can also leave short feedback notes when something in the
workflow got in their way, which is how Tusker itself gets improved.

## A command line built for agents

People can use the `tusker` command, but it's written for agents first. Every
command has a one-line summary plus "use this when" and "don't use this when"
lines, the same idea as the docs. An agent can find the right command with a
plain text search instead of reading a manual:

```
$ tusker help | grep "^work "
work      tusker start     Mark a task as yours before you work on it.
work      tusker done      Record finished work; the task closes at your HEAD.
work      tusker review    Record a reviewer's verdict on a task.
work      tusker stop      Stop work without finishing: release, fail, or cancel a task; pause a wave.
...
```

The command writes the file headers and IDs, so agents don't spend effort
getting the format right. Every command can answer in JSON. If two agents edit
the same task at once, the second one is told to re-read it first instead of
overwriting the other's change.

## What you need, and what's optional

All you need is the files in your repo, the `tusker` command, and the Tusker
skill so your agent knows how to use them.

Everything else is optional: a background runner that hands ready tasks to
agents using the Claude Code and Codex logins you already have, a page in your
browser (`tusker serve`) for reading and editing tasks and docs, and a Mac app
with Spotlight search. The background runner is being rebuilt and is switched
off for now.

As agents get better at keeping track of work on their own, we expect this
optional layer to matter less, and maybe to go away. The files are the part
meant to last.

![The repo files and the command line are the core; the background runner, web page and Mac app are optional](docs/media/layers.png)

## How to use it

1. **Install it.** Ask your agent: *"Install the Tusker command from
   github.com/srv1n/tusker and set up its skill in this repo."* (Or do it by
   hand; see below.)
2. **Plan as you normally would.** Talk the feature through with your agent.
   It helps to ask it to question you hard about the details until there's
   nothing left to guess.
3. **Turn it into tasks.** At the end, say something like:

   > Write detailed Tusker tasks for the whole spec, organize them in waves,
   > and start the work. It only counts as done when every task is done.

4. **Check the plan.** Read the tasks and fix anything that's wrong. This is
   the part that matters most: you're deciding what "finished" means before
   any code exists.
5. **Come back any time.** Tomorrow, in a fresh chat, or with a different
   agent, the plan and its progress are still there. Say *"Work the next ready
   Tusker task"* and carry on.

## Installing by hand

You need Go and Bun 1.3.14.

```sh
git clone https://github.com/srv1n/tusker && cd tusker
make install         # the tusker command, the agent skills, and the Mac app on macOS

cd /path/to/your/project
tusker init --yes    # adds the .tusker/ folder
```

## Where the files live

Everything sits in a `.tusker/` folder in your repo, so it shows up in Git
history and pull requests like any other change:

```
.tusker/
  SKILL.md          front page for your project's docs
  knowledge/        notes and decisions, with an index per area
  work/
    tasks/          one file per task
    waves/          tasks grouped and put in order
    epics/          bigger features made of several waves
    gates/          things waiting on you
```

## Commands you'll see

Your agent runs these for you, but it helps to know them:

| Command | What it does |
| --- | --- |
| `tusker list --next` | Show the next task that's ready to start |
| `tusker show <ID>` | Show a task, wave or doc page |
| `tusker skill route "<job>"` | List the pages to read for a job |
| `tusker start <ID>` | Mark a task as taken |
| `tusker done <ID>` | Record a task as finished |
| `tusker new gate --blocks <ID>` | Park a task until a person does something |
| `tusker help` | Every command, one line each |

## More

- [How the parts fit together](docs/system/00-overview.md)
- [Tasks and checks in detail](docs/system/tasks-and-proof.md)
- [Docs and project knowledge](docs/system/knowledge-and-feedback.md)
- [Every command](docs/system/cli.md)
- [Running tasks in the background](docs/system/orchestration.md)
- [Setting up agents and models](docs/system/runners-and-acp.md)
- [Working on Tusker itself](docs/development.md)

## License

[MIT](LICENSE)
