# Installing and removing Tusker

These steps are written for a coding agent to follow on the user's behalf. A
person can follow them too.

Rules for the agent:

- Work in the user's project unless a step says otherwise.
- Before installing a missing tool, or before deleting anything, show the user
  what you are about to do and wait for a yes.
- If a step fails, stop and show the user the error. Don't work around it.

## Install

### 1. Check the tools

Tusker builds from source. It needs Git, Go, Bun 1.3.14 and `make`, on macOS or
Linux.

```sh
git --version
go version
bun --version
make --version
```

If Go or Bun is missing, tell the user and offer to install it (for example
`brew install go` and `curl -fsSL https://bun.sh/install | bash -s "bun-v1.3.14"`).

### 2. Get the code and build it

Keep this folder after installing: the `tusker` command on the PATH points into
it.

```sh
git clone https://github.com/srv1n/tusker ~/.local/share/tusker
cd ~/.local/share/tusker
make install-user
```

`make install-user` builds the `tusker` command, links it into `~/.local/bin`,
and installs the Tusker skill for Claude Code and Codex.

If the user is on a Mac and wants the Tusker app as well, run `make install`
instead. It does the same and adds the app to `~/Applications`.

If `~/.local/bin` is not on the PATH, tell the user and offer to add it to their
shell profile.

### 3. Check it works

```sh
tusker version
```

### 4. Set up the project

Ask the user whether to add a short Tusker note to the project's `AGENTS.md`
and `CLAUDE.md`, so every agent that opens the project knows Tusker is in use.
Then go back to the project and run one of these:

```sh
cd /path/to/the/project
tusker init --yes                   # adds a .tusker/ folder and nothing else
tusker init --yes --with-pointers   # also adds the note to AGENTS.md and CLAUDE.md
```

### 5. Tell the user it's ready

Tell the user that Tusker is installed, that agent sessions started from now on
will have the Tusker skill (an agent that is already running may need a
restart), and that they can now plan a feature with you and then say:

> Write detailed Tusker tasks for the whole spec, organize them in waves, and
> start the work. It only counts as done when every task is done.

## Update

```sh
cd ~/.local/share/tusker
git pull
make install-user     # or make install, if the Mac app is installed
```

## Remove

There are two parts: Tusker's files in a project, and Tusker on the machine.
Ask the user which they want. Every delete below shows a preview first; show
that preview to the user and only continue if they say yes.

### From one project

This deletes the project's `.tusker/` folder, which holds its tasks, waves and
notes. Suggest the user commits or copies anything they want to keep first.
Pages under `docs/system/` and the project's own code are not touched.

```sh
cd /path/to/the/project
tusker reset --no-init              # preview
tusker reset --no-init --yes        # delete
```

This also removes Tusker's skill copies inside the project and the Tusker block
in `AGENTS.md` and `CLAUDE.md`, if they were added.

Repeat for each project the user wants to clean up. Do this before removing
Tusker from the machine, because it needs the `tusker` command.

### From the machine

```sh
tusker uninstall                    # preview
tusker uninstall --yes              # delete
```

This removes the `tusker` command, the Tusker skill for Claude Code and Codex,
Tusker's settings, the background service if it was turned on, and its logs.
Add `--state` to also delete the history of background runs.

The preview ends with a list of projects Tusker knows about. Those projects
still have their `.tusker/` folders; see "From one project" above.

If the Mac app is installed:

```sh
cd ~/.local/share/tusker
make mac-uninstall
```

Last, delete the source folder:

```sh
rm -rf ~/.local/share/tusker
```
