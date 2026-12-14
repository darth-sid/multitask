package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/darth-sid/multitask/internal/config"
	"github.com/darth-sid/multitask/internal/git"
	"github.com/darth-sid/multitask/internal/tmux"
)

func TestFailedCreateRollsBack(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	const socket = "mt-test-rollback"
	t.Setenv("MULTITASK_TMUX_SOCKET", socket)
	t.Cleanup(func() { exec.Command("tmux", "-L", socket, "kill-server").Run() })

	root := git.Canon(t.TempDir())
	gitT(t, root, "init", "-q", "-b", "main")
	gitT(t, root, "commit", "-q", "--allow-empty", "-m", "init")
	gitT(t, root, "branch", "existing")
	dir := git.Canon(t.TempDir())
	cfg := config.Default()
	cfg.WorktreeDir = filepath.Join(dir, "nested", "{branch}")
	cfg.DefaultAgent = config.AgentNone
	cfg.Setup = []string{"touch made-by-setup"}
	a := &App{Root: root, Name: "repo", Config: cfg, Tmux: tmux.New()}

	assertRolledBack := func(when string) {
		t.Helper()
		if left, _ := os.ReadDir(dir); len(left) != 0 {
			t.Errorf("%s: left %v in the worktree directory", when, left)
		}
		if wts, err := git.Worktrees(root); err != nil || len(wts) != 1 {
			t.Errorf("%s: worktrees = %+v, %v; want only the source folder", when, wts, err)
		}
		branches, err := git.LocalBranches(root)
		if got := strings.Join(branches, " "); err != nil || got != "existing main" {
			t.Errorf("%s: branches = %q, %v; want the two it started with", when, got, err)
		}
		if bases := git.BranchBases(root); len(bases) != 0 {
			t.Errorf("%s: left bases %v", when, bases)
		}
	}

	// tmux rejects a tab in a window name.
	for _, branch := range []string{"new", "existing"} {
		if _, err := a.Create(CreateOpts{Branch: branch, Agent: "true\tx"}); err == nil {
			t.Fatalf("Create(%s) should fail", branch)
		}
		assertRolledBack("session failure on " + branch)
	}

	if _, err := a.Create(CreateOpts{Branch: "new", Agent: "mt-no-such-agent"}); err == nil {
		t.Fatal("Create with a mistyped agent should fail")
	}
	assertRolledBack("missing agent")

	// git leaves the worktree and branch behind when this hook fails.
	hooks := filepath.Join(root, ".git", "hooks")
	gitT(t, root, "config", "core.hooksPath", hooks)
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooks, "post-checkout"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Create(CreateOpts{Branch: "new"}); err == nil {
		t.Fatal("Create with a failing hook should fail")
	}
	assertRolledBack("hook failure")
}

func TestCreateLeavesAnOccupiedPathAlone(t *testing.T) {
	t.Setenv("MULTITASK_TMUX_SOCKET", "mt-test-no-server")
	root := git.Canon(t.TempDir())
	gitT(t, root, "init", "-q", "-b", "main")
	gitT(t, root, "commit", "-q", "--allow-empty", "-m", "init")
	dir := t.TempDir()
	cfg := config.Default()
	cfg.WorktreeDir = filepath.Join(dir, "{branch}")
	a := &App{Root: root, Name: "repo", Config: cfg, Tmux: tmux.New()}

	file := filepath.Join(dir, "taken", "keep")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Create(CreateOpts{Branch: "taken"}); err == nil {
		t.Error("Create over an existing directory should fail")
	}
	if _, err := os.Stat(file); err != nil {
		t.Errorf("the existing directory was touched: %v", err)
	}
}
