package tmux

import (
	"os/exec"
	"strings"
	"testing"
)

func TestTrailingSemicolonSurvives(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	const socket = "mt-test-semicolon"
	t.Setenv("MULTITASK_TMUX_SOCKET", socket)
	t.Cleanup(func() { exec.Command("tmux", "-L", socket, "kill-server").Run() })

	c := New()
	// tmux reads a trailing ";" in an argument as the end of the command.
	for name, branch := range map[string]string{"repo/a": "foo;", "repo/b": `bar\;`, "repo/c": "a;b"} {
		if err := c.CreateSession(CreateSpec{Name: name, Dir: t.TempDir(), Repo: "/repo", Branch: branch}); err != nil {
			t.Fatal(err)
		}
		got, err := c.run("show-options", "-v", "-t", exactPane(name), OptBranch)
		if err != nil || got != branch {
			t.Errorf("branch = %q, %v; want %q", got, err, branch)
		}
	}
}

func TestFailedCreateSessionLeavesNoSession(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	const socket = "mt-test-partial"
	t.Setenv("MULTITASK_TMUX_SOCKET", socket)
	t.Cleanup(func() { exec.Command("tmux", "-L", socket, "kill-server").Run() })

	c := New()
	// Too long for tmux to send, which fails only once the session exists.
	err := c.CreateSession(CreateSpec{Name: "repo/a", Dir: t.TempDir(), Agent: "a", AgentCmd: strings.Repeat("x", 100_000)})
	if err == nil {
		t.Fatal("want an error")
	}
	if c.HasSession("repo/a") {
		t.Error("the half-built session was left behind")
	}
}
