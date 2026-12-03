package tmux

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// User options multitask stores on the sessions it manages. Keeping state in
// tmux means plain tmux usage stays in sync and nothing needs a separate store.
const (
	OptManaged   = "@mt_managed"
	OptRepo      = "@mt_repo"
	OptBranch    = "@mt_branch"
	OptWorktree  = "@mt_worktree"
	OptAgent     = "@mt_agent"
	OptAgentPane = "@mt_agent_pane"
	OptState     = "@mt_state"
	OptRole      = "@mt_role"
)

type Client struct {
	// socket selects a separate tmux server (tmux -L), mainly for testing.
	socket string
}

func New() *Client {
	return &Client{socket: os.Getenv("MULTITASK_TMUX_SOCKET")}
}

func (c *Client) argv(args ...string) []string {
	if c.socket != "" {
		return append([]string{"-L", c.socket}, args...)
	}
	return args
}

func (c *Client) run(args ...string) (string, error) {
	cmd := exec.Command("tmux", c.argv(args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("tmux %s: %s", args[0], msg)
	}
	return strings.TrimRight(string(out), "\n"), nil
}

// exact prevents tmux from prefix-matching session names in targets.
func exact(name string) string { return "=" + name }

// exactPane is for commands whose -t is a pane target (e.g. set-option),
// where a bare session name is not resolved.
func exactPane(name string) string { return "=" + name + ":" }

type Session struct {
	Name      string
	Repo      string
	Branch    string
	Worktree  string
	Agent     string
	AgentPane string
	State     string
	Attached  bool
}

var sessionFields = []string{
	"#{session_name}", "#{" + OptManaged + "}", "#{" + OptRepo + "}", "#{" + OptBranch + "}",
	"#{" + OptWorktree + "}", "#{" + OptAgent + "}", "#{" + OptAgentPane + "}",
	"#{" + OptState + "}", "#{session_attached}",
}

// ManagedSessions lists sessions created by multitask. No running server is not an error.
func (c *Client) ManagedSessions() ([]Session, error) {
	out, err := c.run("list-sessions", "-F", strings.Join(sessionFields, "\t"))
	if err != nil {
		if isNoServer(err) {
			return nil, nil
		}
		return nil, err
	}
	var sessions []Session
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) != len(sessionFields) || f[1] != "1" {
			continue
		}
		sessions = append(sessions, Session{
			Name: f[0], Repo: f[2], Branch: f[3], Worktree: f[4],
			Agent: f[5], AgentPane: f[6], State: f[7], Attached: f[8] != "0",
		})
	}
	return sessions, nil
}

func isNoServer(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "no server running") || strings.Contains(msg, "error connecting to")
}

func (c *Client) HasSession(name string) bool {
	_, err := c.run("has-session", "-t", exact(name))
	return err == nil
}

type CreateSpec struct {
	Name     string
	Dir      string
	Repo     string
	Branch   string
	Agent    string // display name, "" for none
	AgentCmd string // "" for a shell-only session
}

// CreateSession builds an agent window and a shell window. The agent command
// is typed into an interactive shell rather than run as the window's command,
// so quitting the agent leaves a usable shell instead of closing the window.
func (c *Client) CreateSession(spec CreateSpec) error {
	firstName := "shell"
	if spec.AgentCmd != "" {
		firstName = spec.Agent
	}
	firstPane, err := c.run("new-session", "-d", "-s", spec.Name, "-n", firstName, "-c", spec.Dir, "-P", "-F", "#{pane_id}")
	if err != nil {
		return err
	}

	opts := map[string]string{
		OptManaged:  "1",
		OptRepo:     spec.Repo,
		OptBranch:   spec.Branch,
		OptWorktree: spec.Dir,
		OptAgent:    spec.Agent,
	}
	if spec.AgentCmd != "" {
		opts[OptAgentPane] = firstPane
	}
	for k, v := range opts {
		if _, err := c.run("set-option", "-t", exactPane(spec.Name), k, v); err != nil {
			return err
		}
	}

	if spec.AgentCmd == "" {
		return c.setRole(firstPane, "shell")
	}

	shellPane, err := c.run("new-window", "-d", "-n", "shell", "-t", exactPane(spec.Name), "-c", spec.Dir, "-P", "-F", "#{pane_id}")
	if err != nil {
		return err
	}
	if err := c.setRole(firstPane, "agent"); err != nil {
		return err
	}
	if err := c.setRole(shellPane, "shell"); err != nil {
		return err
	}
	_, err = c.run("send-keys", "-t", firstPane, spec.AgentCmd, "Enter")
	return err
}

// setRole tags the window containing pane, so the agent window can be found
// even after the user renames or reorders windows.
func (c *Client) setRole(pane, role string) error {
	_, err := c.run("set-option", "-w", "-t", pane, OptRole, role)
	return err
}

func (c *Client) KillSession(name string) error {
	_, err := c.run("kill-session", "-t", exact(name))
	return err
}

func InsideTmux() bool { return os.Getenv("TMUX") != "" }

func (c *Client) SwitchClient(name string) error {
	_, err := c.run("switch-client", "-t", exact(name))
	return err
}

// SwitchNamedClient moves a specific client, for callers like key bindings
// that run outside any pane and so have no "current" client.
func (c *Client) SwitchNamedClient(client, name string) error {
	_, err := c.run("switch-client", "-c", client, "-t", exact(name))
	return err
}

// BindPrefixKey binds key in the prefix table to a shell command. With no
// server running there is nothing to bind yet, so that is not an error.
func (c *Client) BindPrefixKey(key, shellCmd string) error {
	_, err := c.run("bind-key", "-T", "prefix", key, "run-shell", shellCmd)
	if err != nil && isNoServer(err) {
		return nil
	}
	return err
}

// AttachCommand is for callers that need to run attach as a child process
// and regain the terminal afterwards (e.g. a TUI suspending itself).
func (c *Client) AttachCommand(name string) *exec.Cmd {
	cmd := exec.Command("tmux", c.argv("attach-session", "-t", exact(name))...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd
}

// Attach switches the current client when already inside tmux; otherwise it
// replaces this process with `tmux attach` so the terminal is handed over cleanly.
func (c *Client) Attach(name string) error {
	if InsideTmux() {
		return c.SwitchClient(name)
	}
	bin, err := exec.LookPath("tmux")
	if err != nil {
		return err
	}
	argv := append([]string{"tmux"}, c.argv("attach-session", "-t", exact(name))...)
	return syscall.Exec(bin, argv, os.Environ())
}

// CaptureWindow returns the visible contents (with colours) of the active pane
// in the session's window tagged with role.
func (c *Client) CaptureWindow(session, role string) (string, error) {
	out, err := c.run("list-windows", "-t", exactPane(session), "-F", "#{window_id}\t#{"+OptRole+"}")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		id, r, _ := strings.Cut(line, "\t")
		if r == role {
			return c.run("capture-pane", "-p", "-e", "-t", id)
		}
	}
	return "", fmt.Errorf("no %s window", role)
}

// NewCommandSession starts a detached session whose only window runs command.
func (c *Client) NewCommandSession(name, dir string, command ...string) error {
	args := []string{"new-session", "-d", "-s", name, "-c", dir}
	if c.socket != "" {
		args = append(args, "-e", "MULTITASK_TMUX_SOCKET="+c.socket)
	}
	_, err := c.run(append(args, command...)...)
	return err
}

func (c *Client) SetSessionOption(name, key, value string) error {
	_, err := c.run("set-option", "-t", exactPane(name), key, value)
	return err
}
