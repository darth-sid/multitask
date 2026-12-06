# multitask

Go CLI + Bubble Tea TUI that manages git worktrees as tmux sessions running coding agents.
User-facing behaviour is documented in README.md; keep it in sync with changes.

## Principles

- Simplest thing that works. Plain tmux must keep working alongside the tool: the TUI is an
  optional layer, never a requirement.
- No database or state files. State lives in tmux user options (`@mt_*` on sessions,
  windows, panes) and git config (`branch.<name>.multitask-base`), so it disappears with
  the thing it describes.
- Claude Code is the only first-class agent. Others are launched as plain commands and must
  degrade gracefully (state `running`); don't claim support for them in docs.
- Commit messages are a single line.

## Layout

- `cmd/multitask/main.go`: cobra commands, completions, `bindHomeKey`. `version` is set via
  `-ldflags "-X main.version=..."`.
- `internal/app`: core logic. `app.go` joins worktrees with sessions (`List`, `Create`,
  `Remove`); `state.go` resolves agent state and writes the Claude hooks file; `tree.go`
  builds the branch tree.
- `internal/tmux`: the only place that shells out to tmux.
- `internal/git`: the only place that shells out to git.
- `internal/config`: TOML config, layered defaults → global → repo `.multitask.toml`.
  Worktrees default to `{data}/worktrees/{repo}.{branch}` (XDG data dir).
  Unknown keys are errors. Negative `quiet_seconds` disables silence detection.
- `internal/tui`: Bubble Tea v2 (`charm.land/*` import paths, `tea.View` return type).

## Non-obvious decisions

- **Windows, not panes.** Each session has an agent window and a shell window, tagged with
  `@mt_role` so they can be found after the user renames or reorders them.
- **The agent is typed into a shell** (`send-keys`), not run as the window command, so
  quitting the agent leaves a usable shell.
- **tmux targets:** use `=name` for exact session match; commands taking a pane target
  (`set-option`, `list-windows`) need `=name:` or they fail with "no such session".
- **Agent state priority:** hook-reported state wins → else exited check → else silence
  (only if `quiet_seconds >= 0`) → else `running`. Exited = the pane's foreground command
  equals `#{default-shell}`; don't compare against "is it a shell" since agents may run via
  `sh` wrappers. Hook state is cleared when the agent exits.
- **Claude hooks** go in a generated file passed with `claude --settings`, which layers on
  the user's settings without touching `~/.claude` or the worktree. `notify` must never exit
  non-zero (Claude shows "hook failed") and ignores extra args. `done` becomes `asked` when
  the Stop payload's `last_assistant_message` ends with a question.
- **Old states:** `waiting` comes from hooks of older builds still loaded in running
  agents; it maps to `maybe-waiting`. Keep accepting it.
- **Home session** sets `detach-on-destroy off` so quitting the TUI doesn't drop the
  client out of tmux. `prefix + <home_key>` is bound
  on every run via `run-shell` with `#{q:pane_current_path}` and `#{q:client_name}`, since
  key bindings have no current client.
- **TUI self re-exec:** a long-running home TUI re-execs itself when its binary's mtime
  changes (after 1s settle), otherwise it keeps creating sessions with stale hook code.
- **Branch tree parents:** recorded base wins if the ref still resolves; otherwise nearest
  strict ancestor among open branches + base branch. Branches at the same tip as a
  candidate are excluded (a fresh branch would otherwise look like main's parent).

## Testing

- `go test ./...` covers config, state resolution, ordering, hooks wrapping and the tree
  (against a real temp git repo).
- For end-to-end checks never touch the user's tmux server: set
  `MULTITASK_TMUX_SOCKET=<name>` to use `tmux -L <name>`, and `XDG_STATE_HOME` to a temp
  dir. Work in a scratch repo, then `tmux -L <name> kill-server`.
- Drive the TUI by running it in a detached session, `send-keys`, and `capture-pane -p`.
- A fake `claude` script on PATH that reads `--settings` and runs the hook commands
  simulates agent states without a real agent.
- Known limits: `send-keys` (even `-K`) does not trigger prefix key bindings, so test
  `home_key` by running its expanded command by hand. A fake client
  (`script -q /dev/null tmux attach`) needs stdin kept open (`sleep N |`) or the shell exits.

## Releasing

Distributed through the Homebrew tap `darth-sid/homebrew-tap` as a source formula with
bottles (`Formula/multitask.rb`):

1. Make sure `main` is good (`go test ./...`), then tag and push:
   `git tag vX.Y.Z && git push origin vX.Y.Z`. The tag is the only place the version is set,
   and pushing it is the only manual release step.
2. The tap's daily `autobump` workflow (or a manual run of it) sees the new tag and opens a
   PR updating `url` and `sha256`. It authenticates as a GitHub App (variable
   `BREW_COMMIT_CLIENT_ID`, secret `BREW_COMMIT_PRIVATE_KEY`) because PRs opened with `GITHUB_TOKEN`
   don't trigger CI; app tokens are minted per run, so nothing needs rotating.
3. The tap's `tests` workflow builds bottles on the PR and runs the formula's test.
4. When tests pass, `publish` runs `brew pr-pull` automatically: it uploads the bottles to a
   GitHub Release on the tap, adds the `bottle do` block and pushes to main. A red PR means
   nothing was published; fix it and release a new patch version.

Never move or delete a released tag: the formula's sha256 pins the tarball.
