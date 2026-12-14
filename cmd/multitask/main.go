package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/darth-sid/multitask/internal/app"
	"github.com/darth-sid/multitask/internal/config"
	"github.com/darth-sid/multitask/internal/git"
	"github.com/darth-sid/multitask/internal/tmux"
	"github.com/darth-sid/multitask/internal/tui"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if err := rootCmd().Execute(); err != nil {
		os.Exit(1)
	}
}

func loadApp() (*app.App, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	return app.Load(cwd)
}

func rootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:          "multitask",
		Short:        "Manage git worktrees as tmux sessions with coding agents",
		Version:      version,
		SilenceUsage: true,
		RunE:         runRoot,
	}
	root.Flags().Bool(strings.TrimPrefix(inlineFlag, "--"), false, "run the TUI in this terminal instead of the home tmux session")
	// Set by the home_key binding, which runs outside any pane and has no terminal.
	root.Flags().String("client", "", "tmux client to switch to the home session")
	root.Flags().MarkHidden("client")
	root.AddCommand(newCmd(), listCmd(), attachCmd(), removeCmd(), diffCmd(), notifyCmd(), statusCmd(), configCmd())
	return root
}

const inlineFlag = "--inline"

// runRoot goes to the home session, where the TUI keeps running, and falls
// back to `ls` when piped. The TUI runs in this terminal only when asked, or
// when this terminal is the home session.
func runRoot(cmd *cobra.Command, args []string) error {
	if client, _ := cmd.Flags().GetString("client"); client != "" {
		err := runHome(client)
		if err != nil {
			// run-shell would report only the command and its exit status.
			return tmux.New().ShowMessage(client, "multitask: "+err.Error())
		}
		return nil
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return runList(cmd, args)
	}
	t := tmux.New()
	if inline, _ := cmd.Flags().GetBool("inline"); !inline && t.CurrentSession() != app.HomeSession {
		return runHome("")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	ws, err := app.NewWorkspace(cwd)
	if err != nil {
		return err
	}
	bindHomeKey(ws.Tmux)
	ws.Home = t.CurrentSession() == app.HomeSession
	return tui.Run(ws)
}

// bindHomeKey is applied on every run rather than via tmux.conf, so the
// binding follows the config and survives tmux server restarts.
func bindHomeKey(t *tmux.Client) {
	cfg, err := config.Load("")
	if err != nil {
		return
	}
	key := cfg.HomeKey
	if key == "" || key == config.AgentNone {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	shellCmd := fmt.Sprintf("cd #{q:pane_current_path} && %s --client #{q:client_name}", app.ShellQuote(exe))
	if err := t.BindPrefixKey(key, shellCmd); err != nil {
		fmt.Fprintln(os.Stderr, "warning: home_key:", err)
	}
}

func notifyCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "notify <working|needs-input|asked|done>",
		Short: "Report the agent's state for the current tmux session (called by agent hooks)",
		Long: "Report the agent's state for the tmux session containing $TMUX_PANE.\n" +
			"Extra arguments are ignored, so it can be used directly as a hook or notify command.\n\n" +
			"For \"done\", a Claude Code Stop hook payload on stdin is read and, with detect_questions\n" +
			"enabled, a final message ending in a question is recorded as \"asked\".",
		Args:      cobra.MinimumNArgs(1),
		ValidArgs: []string{string(app.StateWorking), string(app.StateNeedsInput), string(app.StateAsked), string(app.StateDone)},
		RunE: func(cmd *cobra.Command, args []string) error {
			state := app.State(args[0])
			switch state {
			case app.StateWorking, app.StateNeedsInput, app.StateAsked, app.StateDone, app.StateLegacyWaiting:
			default:
				return fmt.Errorf("state must be %q, %q, %q or %q", app.StateWorking, app.StateNeedsInput, app.StateAsked, app.StateDone)
			}
			pane := os.Getenv("TMUX_PANE")
			if pane == "" {
				return nil
			}
			if state == app.StateDone && finalMessageAsks() {
				state = app.StateAsked
			}
			// Failures are swallowed: a hook error would interrupt the agent
			// over something that only affects multitask's display.
			_ = tmux.New().SetState(pane, string(state))
			return nil
		},
	}
}

// finalMessageAsks reads a Claude Code Stop hook payload from stdin and
// reports whether the turn ended with a question, when detect_questions is on.
func finalMessageAsks() bool {
	if term.IsTerminal(int(os.Stdin.Fd())) {
		return false
	}
	cwd, _ := os.Getwd()
	root, _ := git.RepoRoot(cwd)
	cfg, err := config.Load(root)
	if err != nil || !cfg.DetectQuestions {
		return false
	}
	var payload struct {
		LastAssistantMessage string `json:"last_assistant_message"`
	}
	if err := json.NewDecoder(io.LimitReader(os.Stdin, 4<<20)).Decode(&payload); err != nil {
		return false
	}
	return app.EndsWithQuestion(payload.LastAssistantMessage)
}

func statusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Print how many agents are waiting, across all repos (for the tmux status line)",
		Long: "Print e.g. \"1 needs input · 2 done · 1 maybe\" when agents want attention,\n" +
			"and nothing otherwise.\n\n" +
			"  set -g status-right '#(multitask status) %H:%M'",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load("")
			if err != nil {
				return err
			}
			sessions, err := tmux.New().ManagedSessions()
			if err != nil {
				return err
			}
			now := time.Now()
			var states []app.State
			for _, s := range sessions {
				state, _ := app.ResolveState(s, now, cfg.Quiet())
				states = append(states, state)
			}
			if summary := app.Summary(states); summary != "" {
				fmt.Fprintln(cmd.OutOrStdout(), summary)
			}
			return nil
		},
	}
}

// runHome attaches to the session that keeps the TUI running, starting it if
// needed. client is the tmux client to switch, or "" for this terminal.
func runHome(client string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	t := tmux.New()
	root, err := app.StartRoot(t, cwd)
	if err != nil {
		return err
	}
	if !t.HasSession(app.HomeSession) {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if err := t.NewCommandSession(app.HomeSession, root, exe, inlineFlag); err != nil {
			return err
		}
	}
	// A running TUI learns of a repo with no worktrees only from this.
	if err := t.AddHomeRepo(app.HomeSession, root); err != nil {
		return err
	}
	// Quitting the TUI ends this session; move the client to the most
	// recent remaining session instead of detaching it from tmux.
	if err := t.SetSessionOption(app.HomeSession, "detach-on-destroy", "off"); err != nil {
		return err
	}
	bindHomeKey(t)
	// Tells the TUI which row to highlight.
	from := t.CurrentSession()
	if client != "" {
		from = t.ClientSession(client)
	}
	if from != "" && from != app.HomeSession {
		if err := t.SetSessionOption(app.HomeSession, tmux.OptJump, from); err != nil {
			return err
		}
	}
	if client != "" {
		return t.SwitchNamedClient(client, app.HomeSession)
	}
	return t.Attach(app.HomeSession)
}

func newCmd() *cobra.Command {
	var agent, base string
	var detach, noAgent bool
	cmd := &cobra.Command{
		Use:   "new <branch>",
		Short: "Create a worktree and tmux session for a branch",
		Long: "Create a worktree for <branch> (creating the branch from --base if it doesn't exist)\n" +
			"and a tmux session with an agent pane and a shell pane.",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 1 {
				return fmt.Errorf("expected one branch name, got %d words: try %q", len(args), strings.Join(args, "-"))
			}
			return cobra.ExactArgs(1)(cmd, args)
		},
		ValidArgsFunction: completeNewBranch,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := loadApp()
			if err != nil {
				return err
			}
			if noAgent {
				agent = config.AgentNone
			}
			if base == "." {
				if base = git.CurrentBranch("."); base == "" {
					return errors.New("--base .: not on a branch")
				}
			}
			e, err := a.Create(app.CreateOpts{Branch: args[0], Base: base, Agent: agent, Output: cmd.OutOrStdout()})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "created %s at %s\n", e.Session, e.Path)
			bindHomeKey(a.Tmux)
			if detach {
				return nil
			}
			return a.Tmux.Attach(e.Session)
		},
	}
	cmd.Flags().StringVarP(&agent, "agent", "a", "", "agent name from config, or a literal command (default from config)")
	cmd.Flags().StringVarP(&base, "base", "b", "", "base ref for a new branch; \".\" for the current branch (default: config base_branch, else HEAD)")
	cmd.Flags().BoolVarP(&detach, "detach", "d", false, "don't attach to the new session")
	cmd.Flags().BoolVar(&noAgent, "no-agent", false, "create a shell-only session")
	cmd.RegisterFlagCompletionFunc("base", completeRefs)
	cmd.RegisterFlagCompletionFunc("agent", completeAgents)
	return cmd
}

func listCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "List worktrees and their sessions",
		Args:    cobra.NoArgs,
		RunE:    runList,
	}
	cmd.Flags().Bool("tree", false, "nest branches under the branch they were cut from, with commits ahead/behind it")
	return cmd
}

func runList(cmd *cobra.Command, _ []string) error {
	a, err := loadApp()
	if err != nil {
		return err
	}
	entries, err := a.List()
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	tree, _ := cmd.Flags().GetBool("tree")
	rows := make([]app.TreeRow, len(entries))
	for i, e := range entries {
		rows[i].Entry = e
	}
	header := "BRANCH\tSESSION\tAGENT\tSTATE\tCHANGES\tPATH"
	if tree {
		rows = a.Tree(entries)
		header = "BRANCH\tSESSION\tAGENT\tSTATE\tCHANGES\tCOMMITS\tPATH"
	}

	// Group rows have empty cells, so trailing padding is trimmed after aligning.
	var buf bytes.Buffer
	w := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, header)
	now := time.Now()
	for _, r := range rows {
		e := r.Entry
		if r.Group != "" {
			fmt.Fprintln(w, r.Group+strings.Repeat("\t", strings.Count(header, "\t")))
		}
		agent := e.Agent
		if agent == "" {
			agent = "-"
		}
		changes := ""
		if e.Dirty {
			changes = "modified"
		}
		state := e.StateLabel(now)
		if state == "" {
			state = "-"
		}
		cells := []string{r.Prefix + e.Branch + rootMark(e), sessionStatus(e), agent, state, changes}
		if tree {
			cells = append(cells, commitCounts(r))
		}
		fmt.Fprintln(w, strings.Join(append(cells, displayPath(e)), "\t"))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	for _, line := range strings.Split(strings.TrimRight(buf.String(), "\n"), "\n") {
		fmt.Fprintln(out, strings.TrimRight(line, " "))
	}
	if len(entries) == 1 && entries[0].IsRoot {
		fmt.Fprintln(out, "\nno worktrees yet — create one with: multitask new <branch>")
	}
	return nil
}

func rootMark(e app.Entry) string {
	if e.IsRoot {
		return " (source)"
	}
	return ""
}

func commitCounts(r app.TreeRow) string {
	if !r.HasCounts {
		return "-"
	}
	return fmt.Sprintf("↑%d ↓%d", r.Ahead, r.Behind)
}

func sessionStatus(e app.Entry) string {
	switch {
	case !e.HasSession:
		return "stopped"
	case e.Attached:
		return "attached"
	default:
		return "running"
	}
}

func displayPath(e app.Entry) string {
	p := e.Path
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(p, home+string(filepath.Separator)) {
		p = "~" + p[len(home):]
	}
	if !e.HasWorktree {
		p += " (missing)"
	}
	return p
}

func attachCmd() *cobra.Command {
	var agent string
	cmd := &cobra.Command{
		Use:     "attach <name>",
		Aliases: []string{"a"},
		Short:   "Attach to a worktree's session, recreating it if needed",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := loadApp()
			if err != nil {
				return err
			}
			e, err := a.Find(args[0])
			if err != nil {
				return err
			}
			if !e.HasSession {
				if err := a.StartSession(&e, agent); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "started %s\n", e.Session)
			}
			bindHomeKey(a.Tmux)
			return a.Tmux.Attach(e.Session)
		},
		ValidArgsFunction: completeEntries,
	}
	cmd.Flags().StringVarP(&agent, "agent", "a", "", "agent to start if the session must be recreated")
	cmd.RegisterFlagCompletionFunc("agent", completeAgents)
	return cmd
}

func removeCmd() *cobra.Command {
	var opts app.RemoveOpts
	cmd := &cobra.Command{
		Use:     "rm <name>",
		Aliases: []string{"remove"},
		Short:   "Remove a worktree and kill its session",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := loadApp()
			if err != nil {
				return err
			}
			e, err := a.Find(args[0])
			if err != nil {
				return err
			}
			if err := a.CheckRemove(e, opts); err != nil {
				return err
			}
			verb := "removing"
			if e.IsRoot {
				verb = "stopping"
			}
			// Printed before Remove: if we're inside the target session, Remove kills us.
			fmt.Fprintf(cmd.OutOrStdout(), "%s %s\n", verb, e.Session)
			return a.Remove(e, opts)
		},
		ValidArgsFunction: completeEntries,
	}
	cmd.Flags().BoolVarP(&opts.Force, "force", "f", false, "discard uncommitted changes and force-delete the branch")
	cmd.Flags().BoolVarP(&opts.DeleteBranch, "delete-branch", "D", false, "also delete the branch")
	return cmd
}

func diffCmd() *cobra.Command {
	var uncommitted bool
	cmd := &cobra.Command{
		Use:   "diff [name] [-- git-diff-args...]",
		Short: "Show a worktree's changes against its parent branch",
		Long: "Show everything a worktree changed since it branched off its parent (the branch it\n" +
			"sits under in `ls --tree`), uncommitted and untracked files included. With -u, only\n" +
			"changes since the last commit. Defaults to the worktree you're in.\n\n" +
			"Uses git's pager and diff settings. Arguments after -- go to git diff, e.g.\n" +
			"  multitask diff feat/login -- --stat",
		ValidArgsFunction: completeEntries,
		RunE: func(cmd *cobra.Command, args []string) error {
			var extra []string
			if dash := cmd.ArgsLenAtDash(); dash >= 0 {
				args, extra = args[:dash], args[dash:]
			}
			if len(args) > 1 {
				return fmt.Errorf("accepts at most 1 name, received %d", len(args))
			}
			a, err := loadApp()
			if err != nil {
				return err
			}
			entries, err := a.List()
			if err != nil {
				return err
			}
			e, err := diffTarget(a, entries, args)
			if err != nil {
				return err
			}
			parent := ""
			if !uncommitted {
				// A trunk has nothing to compare against, so it shows its uncommitted changes.
				if parent = a.Parent(entries, e.Branch); parent == "" && !e.IsRoot {
					return fmt.Errorf("%s has no parent branch to diff against; use -u for uncommitted changes", e.Branch)
				}
			}
			c, cleanup, err := a.DiffCommand(e, parent, extra...)
			defer cleanup()
			if err != nil {
				return err
			}
			c.Stdin, c.Stdout, c.Stderr = os.Stdin, cmd.OutOrStdout(), cmd.ErrOrStderr()
			if err := c.Run(); err != nil {
				// git has already printed why.
				cmd.SilenceErrors = true
				return err
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&uncommitted, "uncommitted", "u", false, "only changes since the last commit")
	return cmd
}

// diffTarget finds the named worktree, or the one containing the current
// directory when no name is given.
func diffTarget(a *app.App, entries []app.Entry, args []string) (app.Entry, error) {
	if len(args) == 1 {
		return a.Find(args[0])
	}
	cwd, err := os.Getwd()
	if err != nil {
		return app.Entry{}, err
	}
	cwd = git.Canon(cwd)
	// The source folder can contain worktrees, so the deepest match wins.
	var found app.Entry
	for _, e := range entries {
		if cwd == e.Path || strings.HasPrefix(cwd, e.Path+string(filepath.Separator)) {
			if found.Path == "" || len(e.Path) > len(found.Path) {
				found = e
			}
		}
	}
	if found.Path != "" {
		return found, nil
	}
	return app.Entry{}, errors.New("not inside a multitask worktree; name one: multitask diff <name>")
}

func configCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "config",
		Short: "Show the effective configuration and where it was loaded from",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := loadApp()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "# global: %s\n# repo:   %s\n\n", config.GlobalPath(), filepath.Join(a.Root, config.RepoFileName))
			return toml.NewEncoder(out).Encode(a.Config)
		},
	}
}

const noFiles = cobra.ShellCompDirectiveNoFileComp

// completeEntries suggests existing worktrees, described with their session
// status so the shell's menu doubles as a mini `ls`.
func completeEntries(_ *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, noFiles
	}
	a, err := loadApp()
	if err != nil {
		return nil, noFiles
	}
	entries, err := a.List()
	if err != nil {
		return nil, noFiles
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		desc := sessionStatus(e)
		if e.Agent != "" {
			desc += ", " + e.Agent
		}
		if e.Dirty {
			desc += ", modified"
		}
		names = append(names, e.Branch+"\t"+desc)
	}
	return names, noFiles
}

// completeNewBranch suggests local branches that don't have a worktree yet;
// any other name is still accepted and creates a new branch.
func completeNewBranch(_ *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, noFiles
	}
	a, err := loadApp()
	if err != nil {
		return nil, noFiles
	}
	branches, err := git.Branches(a.Root, "refs/heads")
	if err != nil {
		return nil, noFiles
	}
	checkedOut := map[string]bool{}
	if wts, err := git.Worktrees(a.Root); err == nil {
		for _, wt := range wts {
			checkedOut[wt.Branch] = true
		}
	}
	var names []string
	for _, b := range branches {
		if !checkedOut[b] {
			names = append(names, b)
		}
	}
	return names, noFiles
}

func completeRefs(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
	a, err := loadApp()
	if err != nil {
		return nil, noFiles
	}
	refs, _ := git.Branches(a.Root, "refs/heads", "refs/remotes")
	if cur := git.CurrentBranch("."); cur != "" {
		refs = append([]string{".\tcurrent branch (" + cur + ")"}, refs...)
	}
	return refs, noFiles
}

func completeAgents(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
	a, err := loadApp()
	if err != nil {
		return nil, noFiles
	}
	names := []string{config.AgentNone + "\tshell only"}
	for name, cmd := range a.Config.Agents {
		names = append(names, name+"\t"+cmd)
	}
	sort.Strings(names)
	return names, noFiles
}
