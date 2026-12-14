# multitask

Run several coding agents in parallel, each in its own git worktree and tmux session, and
let a small TUI tell you which one needs you.

Every branch gets a worktree and a plain tmux session with two windows: the agent and a
shell. Nothing is hidden behind the TUI: sessions are ordinary tmux sessions you can switch
to, split and script as usual. The TUI is a layer for when you'd rather sit back and let the
agents come to you than cycle through sessions checking on them.

**Agent support.** [Claude Code](https://claude.com/claude-code) is the supported agent:
multitask installs hooks into it to know when it is working, blocked on you, or done. Other
agents (Codex, Aider, Gemini CLI, or any command) can be launched in sessions too, but are
untested and only show as *running*, with no state tracking unless you wire it up (see
[Agent state](#agent-state)).

## Install

```sh
brew install darth-sid/tap/multitask
# or
go install github.com/darth-sid/multitask/cmd/multitask@latest
```

Requires tmux and git 2.31 or newer. Developed and tested on macOS (tmux 3.7, git 2.55);
Linux should work but is untested.

Homebrew installs zsh, bash and fish completions. With `go install`, load them yourself,
e.g. in `~/.zshrc`:

```sh
source <(multitask completion zsh)
```

## Quickstart

```sh
cd ~/code/myrepo
multitask             # opens the TUI, in its own tmux session
```

One TUI covers all your repos. Run `multitask` inside a repo to add it; outside
one, it works only while a worktree or source folder session is running.

In the TUI, press `n`, type a branch name and press `enter`: multitask creates the worktree
and a session with Claude Code running in it. Give the agent a task with `enter` (attach),
then come back with `prefix + h`. When an agent finishes or needs input, it moves to the
top of the list with ✓ or ●.

## Usage

```sh
multitask                           # jump to the TUI, started in its own tmux session if needed (prints `ls` when piped)
multitask --inline                  # run the TUI in this terminal instead
multitask new feat/login            # worktree + session (agent window, shell window), then attach
multitask new fix/bug -a codex -d   # pick an agent, stay detached
multitask new spike --no-agent      # shell only
multitask new feat/login-ui -b .    # branch off the branch you're in (e.g. from its shell window)
multitask ls                        # source folder, worktrees and session status
multitask ls --tree                 # nested by the branch each was cut from
multitask attach feat/login         # attach, recreating the session if it's gone
multitask rm feat/login -D          # remove worktree, kill session, delete branch
multitask diff feat/login           # everything the branch changed since its parent, untracked files too
multitask diff -u                   # uncommitted changes only, in the worktree you're in
multitask diff feat/login -- --stat # pass arguments on to git diff
multitask status                    # "1 needs input · 2 done" across all repos, for the tmux status line
multitask config                    # show effective config
```

Apart from `status` and the TUI, commands act on the repo you're in.

`new` refuses a name git would reject, one differing only in letter case from a branch, a
remote branch's name such as `origin/x`, and `--base` for a branch that already exists.

If `new` fails partway, including when your shell can't find the agent's command, it removes the session, worktree and branch it made (an existing
branch is kept). A failing `setup` command is only reported.

`rm` removes nothing if it would lose work: uncommitted changes, commits on a detached HEAD
that no branch or tag holds, or, with `-D`, an unmerged branch. `-f` overrides.

Sessions are named `<repo>/<branch>`. Worktrees go in
`~/.local/share/multitask/worktrees/<repo>.<branch>` by default (see `worktree_dir`).
If another repo with the same folder name already has that name, the parent folder is added
(`<parent>-<repo>`).

## TUI

The TUI groups worktrees by repo. It shows the repo you start it from, repos with a running
multitask session or a worktree in `~/.local/share/multitask/worktrees/`, repos you've run
`multitask` in since the home session started, and any in the `repos` setting. `n` and
`b` create in the selected row's repo.

Within each repo, the list shows each agent's state, most urgent first:

| | State | Meaning |
|---|---|---|
| ● | needs input | blocked mid-task on a permission prompt or question, or an API error |
| ? | asked | finished its turn by asking you something |
| ✓ | done | finished, ready for the next prompt |
| ◌ | maybe waiting | silent for a while (only with `quiet_seconds`, see below) |
| ◐ | working | busy; dim ◐ is *running*, state unknown |
| ○ | exited / stopped | agent quit back to its shell, or the session isn't running |

`*` marks uncommitted changes. The right side live-previews the agent or shell window, or
the branch's diff.

Each repo's source folder is pinned at the top with ⌂, so you can work in it, on whatever
branch it has checked out, like in any worktree. Switch branches there as usual: its session
stays. It's one checkout, so switching branches also changes the files under an agent running
in it. `d` only stops its session, never touching the folder or branch.

`enter` attach to the previewed window (starts stopped sessions; in the diff preview, opens the pager) · `a` attach · `j/k` move · `tab` agent/shell/diff preview ·
`t` tree/list · `n` new (`branch [agent]`, the agent being a name from `[agents]` or `none`) · `b` new branch off the selected one · `d` remove, keeping the branch · `D` remove and delete the branch · `q` quit

If `d` or `D` would lose work, it says what and asks again: `f` forces it, any other key cancels.

`t` switches to a branch tree: each branch sits under the one it was cut from, with
commits ahead (↑) and behind (↓) it. ↓ means the parent moved on: time to rebase.
Siblings stay sorted by urgency. `multitask new` records the base in git config
(`branch.<name>.multitask-base`); for other branches the parent is the nearest open
branch (or `main`/`master`) in its history, else `base_branch`, else the repo's default
branch. `main` and `master` have no parent.

The diff preview shows everything the branch changed since it left its parent (the branch
it sits under in the tree), uncommitted and untracked files included: a file summary, then
the patch. A branch with no parent, like `main`, shows only its uncommitted changes. `u` switches to only uncommitted changes. Scroll with `J/K`, `ctrl+d/u` or
`pgup/pgdn`, or press `enter` to open it full screen in git's pager (`a` attaches from
the diff preview). `multitask diff` shows the same from any shell.

Inside tmux, `enter` switches client; get back with `prefix + h` (from any session,
starting home if needed, with that session's row selected) or `prefix + L`. multitask binds
`home_key` on the tmux server each time it runs, so no tmux.conf changes are needed.

## Config

Global `~/.config/multitask/config.toml`, overridden per repo by `.multitask.toml`:

```toml
worktree_dir  = "{data}/worktrees/{repo}.{branch}"  # {data} = ~/.local/share/multitask; relative paths are from the repo root; ~ allowed
default_agent = "claude"                        # or "none"
base_branch   = ""                              # empty = current HEAD
setup         = ["cp $MT_REPO_ROOT/.env .env", "npm ci"]
home_key      = "h"                             # prefix + h jumps to home; "none" to disable (global only)
repos         = ["~/code/myrepo"]               # always show these in the TUI (global only)
quiet_seconds = -1                              # silence before a hook-less agent is "maybe waiting"; -1 = never
detect_questions = true                         # a turn ending in a question shows as "asked", not "done"

[agents]
claude = "claude --model opus"                  # add flags, or define your own names
```

`--agent` accepts a name from `[agents]` or a literal command. `claude`, `codex`, `aider`
and `gemini` are predefined as their plain commands.
Setup commands run in the new worktree with `MT_REPO_ROOT`, `MT_WORKTREE` and `MT_BRANCH` set.

## Agent state

- **Claude Code** is launched with `--settings` pointing at a generated hooks file
  (`~/.local/state/multitask/claude-settings.json`), layered on top of your own settings, so
  your `~/.claude` config is untouched. Its hooks call
  `multitask notify working|needs-input|done`; with `detect_questions`, a turn whose final
  message ends in a question is recorded as `asked`.
- **Other agents** show as *running*, state unknown. Two options, neither tested:
  - Set `quiet_seconds` to judge them by output: silent that long shows as *maybe waiting*.
    Silence can't tell needs-input from done, or from a long, quiet command.
  - If the agent can run a command on events, point it at
    `multitask notify <working|needs-input|asked|done>`. It reports for the session of the
    pane it runs in (`$TMUX_PANE`) and ignores extra arguments.
- An agent window back at its shell prompt shows as exited.

Show the waiting count in tmux with `set -g status-right '#(multitask status) %H:%M'`.

## What multitask leaves behind

There's no database; state lives where it belongs:

- **tmux user options** (`@mt_*`) on the sessions it creates. Gone when the sessions are.
- **git config** `branch.<name>.multitask-base`, removed by git when the branch is deleted.
- **`~/.local/share/multitask/worktrees/`**, the worktrees (removed by `multitask rm`).
- **`~/.local/state/multitask/claude-settings.json`**, the generated hooks file.
- **A tmux key binding** for `home_key`, until the tmux server restarts
  (or `tmux unbind-key h`).

To uninstall, `multitask rm` your worktrees (or just kill the sessions), delete the hooks
file and uninstall the binary.
