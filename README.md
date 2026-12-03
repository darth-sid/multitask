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
multitask ls                        # worktrees and session status
multitask attach feat/login         # attach, recreating the session if it's gone
multitask rm feat/login -D          # remove worktree, kill session, delete branch
multitask config                    # show effective config
```

Sessions are plain tmux sessions named `<repo>/<branch>`, each with an agent window
and a shell window. Navigate them however you like.

## TUI

The list shows each worktree's session (● running, ◉ attached, ○ stopped, `*` uncommitted
changes); the right side live-previews the agent or shell window.

`enter` attach (starts stopped sessions) · `j/k` move · `tab` agent/shell preview ·
`n` new (`branch [agent]`) · `d` remove · `q` quit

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

[agents]
claude = "claude"
codex  = "codex"
```

`--agent` accepts a name from `[agents]` or a literal command.
Setup commands run in the new worktree with `MT_REPO_ROOT`, `MT_WORKTREE` and `MT_BRANCH` set.
