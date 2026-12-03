# multitask

Git worktrees as tmux sessions, each with a coding agent and a shell.

```sh
go install ./cmd/multitask     # optional: alias mt=multitask
```

## Usage

```sh
multitask                           # TUI (prints `ls` when piped)
multitask home                      # keep the TUI running in its own tmux session
multitask new feat/login            # worktree + session (agent window, shell window), then attach
multitask new fix/bug -a codex -d   # pick an agent, stay detached
multitask new spike --no-agent      # shell only
multitask new feat/login-ui -b .    # branch off the branch you're in (e.g. from its shell window)
multitask ls                        # worktrees and session status
multitask ls --tree                 # nested by the branch each was cut from
multitask attach feat/login         # attach, recreating the session if it's gone
multitask rm feat/login -D          # remove worktree, kill session, delete branch
multitask status                    # "1 needs input · 2 done" across all repos, for the tmux status line
multitask config                    # show effective config
```

Sessions are plain tmux sessions named `<repo>/<branch>`, each with an agent window
and a shell window. Navigate them however you like.

## TUI

The list shows each agent's state, most urgent first: ● needs input (blocked mid-task on a
permission prompt or question), ? asked (finished by asking you something), ✓ done (finished,
ready for the next prompt), ◌ maybe waiting,
◐ working (dim ◐: running, state unknown), ○ exited or stopped; `*` marks uncommitted changes; the right side live-previews the agent or shell window.

`enter` attach (starts stopped sessions) · `j/k` move · `tab` agent/shell preview ·
`t` tree/list · `n` new (`branch [agent]`) · `b` new branch off the selected one · `d` remove · `q` quit

`t` switches to a branch tree: each branch sits under the one it was cut from, with
commits ahead (↑) and behind (↓) it. ↓ means the parent moved on: time to rebase.
Siblings stay sorted by urgency. `multitask new` records the base in git config
(`branch.<name>.multitask-base`); for other branches the parent is the nearest open
branch in its history, else `base_branch`.

Inside tmux, `enter` switches client; get back with `prefix + h` (from any session of the
repo, starting home if needed) or `prefix + L`. multitask binds `home_key` on the tmux server
each time it runs, so no tmux.conf changes are needed.

## Config

Global `~/.config/multitask/config.toml`, overridden per repo by `.multitask.toml`:

```toml
worktree_dir  = "../{repo}.worktrees/{branch}"  # relative to repo root; ~ allowed
default_agent = "claude"                        # or "none"
base_branch   = ""                              # empty = current HEAD
setup         = ["cp $MT_REPO_ROOT/.env .env", "npm ci"]
home_key      = "h"                             # prefix + h jumps to home; "none" to disable
quiet_seconds = -1                              # silence before a hook-less agent is "maybe waiting"; -1 = never
detect_questions = true                         # a turn ending in a question shows as "asked", not "done"

[agents]
claude = "claude"
codex  = "codex"
```

`--agent` accepts a name from `[agents]` or a literal command.
Setup commands run in the new worktree with `MT_REPO_ROOT`, `MT_WORKTREE` and `MT_BRANCH` set.

## Agent state

- **Claude Code** is launched with `--settings` pointing at a generated hooks file
  (`~/.local/state/multitask/claude-settings.json`), layered on top of your own settings.
  Its hooks call `multitask notify working|needs-input|done`; with `detect_questions`, a turn
  whose final message ends in a question is recorded as `asked`.
- **Other agents** show as *running* (state unknown). Set `quiet_seconds` to judge them by
  output instead: silent that long shows as *maybe waiting*, since silence can't tell
  needs-input from done, or from a long, quiet command.
- Claude API errors (`StopFailure`) show as *needs input*.
- An agent window back at its shell prompt is shown as exited.
- Any agent with a hook or notify mechanism can call `multitask notify <state>` itself.

Show the waiting count in tmux with `set -g status-right '#(multitask status) %H:%M'`.
