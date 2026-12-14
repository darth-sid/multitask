# multitask

CLI and TUI for running several coding agents in parallel: each git branch gets a worktree
and a tmux session with an agent window and a shell window.

**Stack:** Go 1.26, cobra, Bubble Tea / lipgloss / bubbles v2 (`charm.land/*`),
BurntSushi/toml; shells out to git and tmux. Distributed through the Homebrew tap
`darth-sid/homebrew-tap`.

## Commands

```sh
go build -o bin/multitask ./cmd/multitask   # bin/ is gitignored
go test ./...
go vet ./...
gofmt -l .                                  # no output = formatted
```

Release (the tap automates the rest; see its `CLAUDE.md`):

```sh
go test ./... && git tag vX.Y.Z && git push origin vX.Y.Z
```

## Architecture

- `cmd/multitask/main.go`: cobra commands, shell completions, `bindHomeKey`.
- `internal/app`: core logic. `app.go` joins worktrees with sessions (`List`, `Create`,
  `Remove`); `state.go` resolves agent state and writes the Claude hooks file; `tree.go`
  builds the branch tree and resolves a branch's parent; `workspace.go` finds the repos the
  TUI shows; `diff.go` diffs a worktree against its parent's merge-base or HEAD.
- `internal/tmux`: all tmux calls.
- `internal/git`: all git calls.
- `internal/config`: TOML config, layered defaults → `~/.config/multitask/config.toml` →
  repo `.multitask.toml`. Unknown keys are errors, as are `repos` and `home_key` in a repo
  file (global only).
- `internal/tui`: Bubble Tea v2 TUI.
- The TUI covers all repos (one `App` each, rows tagged with theirs); other commands act on
  the current repo.
- State: tmux user options (`@mt_*` on sessions, windows, panes) and git config
  (`branch.<name>.multitask-base`). The Claude hooks file is
  `~/.local/state/multitask/claude-settings.json`; worktrees default to
  `~/.local/share/multitask/worktrees/{repo}.{branch}`.
- Agent state: hook-reported state wins → else exited (pane's foreground command equals
  `#{default-shell}`) → else silence, if `quiet_seconds >= 0` → else `running`.
- Claude hooks call `multitask notify <state>`; `done` becomes `asked` when the Stop
  payload's `last_assistant_message` ends with a question.

## Style & conventions

- Call tmux only from `internal/tmux` and git only from `internal/git`.
- tmux targets: `=name` for an exact session; pane-target commands (`set-option`,
  `list-windows`) need `=name:`.
- Find windows by their `@mt_role` option, not by name or index.
- Keep README.md in sync with user-facing changes.
- In docs, describe non-Claude agents as untested, launched as plain commands.

## Workflow & gotchas

- A bug fix comes with a test that catches the bug: add one, or fix or extend an existing one.
- End-to-end checks: never touch the user's tmux server. Set `MULTITASK_TMUX_SOCKET=<name>`
  (uses `tmux -L <name>`) and point `XDG_STATE_HOME`, `XDG_DATA_HOME` and `XDG_CONFIG_HOME`
  at temp dirs; work in a scratch repo, then `tmux -L <name> kill-server`.
- Drive the TUI in a detached session with `send-keys` and read it with `capture-pane -p`.
- Simulate agent states with a fake `claude` script on PATH that reads `--settings` and
  runs the hook commands.
- `send-keys` (even `-K`) doesn't trigger prefix key bindings: test `home_key` by running
  its expanded command by hand.
- A fake client (`script -q /dev/null tmux attach`) needs stdin kept open (`sleep N |`).
- `notify` must never exit non-zero: Claude shows "hook failed".
- Keep accepting the `waiting` state: older builds' hooks still send it.
- The Homebrew formula relies on these; keep them working or update the formula:
  - `go build ./cmd/multitask` with `-X main.version=<version>`; `--version` prints it.
  - `multitask completion bash|zsh|fish` works outside a repo.
  - `multitask ls` in a fresh `git init` repo with no tmux server prints "no worktrees yet"
    (below the source folder's row).
  - tmux is the only runtime dependency.
- Never move or delete a released tag: the formula's sha256 pins its tarball.

## Decisions

- A failed `Create` removes everything it made, and `CreateSession` leaves no half-built
  session — a partial worktree or branch blocks the retry. `setup` failures are only
  reported: the worktree is usable and can be finished by hand.
- The agent command is looked up with `type` in an interactive `default-shell` before the
  session is made — it is typed into a shell, so a typo would otherwise pass unnoticed, and
  a PATH lookup would refuse aliases and functions.
- One TUI and one home session for all repos. Bare `multitask` always goes to the home
  session, starting it if needed; `--inline` (what the session itself runs) is the odd path.
  Each run inside a repo registers it, even with no worktrees or sessions. Outside a repo it
  runs only while a managed session exists (the home session doesn't count), starting from
  that session's repo. A bare `multitask` typed inside the home session runs inline, so
  sessions started by older builds, which re-exec with bare args, don't loop.
- Plain tmux stays fully usable; the TUI is an optional layer — the tool should fit an
  existing tmux workflow rather than replace it.
- No database or state files — state in tmux options and git config disappears with the
  session or branch it describes.
- Separate agent and shell windows, not panes — the user's preferred layout.
- The agent is typed into an interactive shell (`send-keys`), not run as the window
  command — quitting the agent leaves a usable shell.
- Claude Code is the only first-class agent — it is the only one tested; others show as
  `running`.
- Claude hooks are passed with `claude --settings <generated file>` — it layers on the
  user's settings without touching `~/.claude` or the worktree.
- Exited detection compares against `#{default-shell}`, not "is it a shell" — agents may
  run via `sh` wrappers.
- Silence detection is off by default (`quiet_seconds = -1`) — silence can't tell
  needs-input from done or a quiet command.
- The home session sets `detach-on-destroy off` — quitting the TUI shouldn't drop the
  client out of tmux.
- `home_key` is bound on every run via `run-shell` with `#{q:pane_current_path}` and
  `#{q:client_name}` — the binding follows config without tmux.conf edits, and key
  bindings have no current client.
- A long-running TUI re-execs itself when its binary's mtime changes (after 1s) — otherwise
  it keeps creating sessions with stale hook code.
- Worktrees live flat in the XDG data dir as `{repo}.{branch}` — keeps repos' parent
  folders clean, and `rm` leaves no empty folders.
- Diffs show untracked files by marking them intent-to-add in a temp copy of the index
  (`GIT_INDEX_FILE`) — never touch the worktree's real index, the agent is using it.
- Branch tree parents: `main`/`master` have none; else a recorded base wins if it still
  resolves, else the nearest strict ancestor among open branches, the trunks and the base
  branch (`base_branch`, else origin's HEAD, else `main`/`master`), excluding branches at
  the same tip — a fresh branch would otherwise look like its base's parent.
- The source folder is a pinned row with a session named `<repo>/@root` — the branch checked
  out there changes, so the session name can't include it. `@` can't appear in a slug. It is
  never removed, only its session stopped.
