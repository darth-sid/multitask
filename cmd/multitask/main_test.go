package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/darth-sid/multitask/internal/app"
	"github.com/darth-sid/multitask/internal/git"
)

func TestDiffTargetFromCwd(t *testing.T) {
	dir := git.Canon(t.TempDir())
	// feat2's path has feat's as a string prefix; only a real parent dir counts.
	entries := []app.Entry{
		{Branch: "main", Path: dir, IsRoot: true},
		{Branch: "feat", Path: filepath.Join(dir, "repo.feat")},
		{Branch: "feat2", Path: filepath.Join(dir, "repo.feat2")},
	}
	for _, e := range entries {
		if err := os.MkdirAll(filepath.Join(e.Path, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cases := map[string]string{
		filepath.Join(dir, "repo.feat"):         "feat",
		filepath.Join(dir, "repo.feat2"):        "feat2",
		filepath.Join(dir, "repo.feat2", "sub"): "feat2",
		dir:                                     "main", // the source folder contains the worktrees
	}
	for cwd, want := range cases {
		t.Chdir(cwd)
		e, err := diffTarget(&app.App{}, entries, nil)
		if want == "" {
			if err == nil {
				t.Errorf("from %s: got %s, want an error", cwd, e.Branch)
			}
			continue
		}
		if err != nil || e.Branch != want {
			t.Errorf("from %s: got %q, %v; want %s", cwd, e.Branch, err, want)
		}
	}
}

func TestRootEntryPoints(t *testing.T) {
	root := rootCmd()
	if root.Flags().Lookup("inline") == nil {
		t.Error("the TUI should be runnable in this terminal with --inline")
	}
	if f := root.Flags().Lookup("client"); f == nil || !f.Hidden {
		t.Error("the key binding switches clients through a hidden --client flag")
	}
}

func TestNewWantsOneBranchName(t *testing.T) {
	cmd := newCmd()
	err := cmd.Args(cmd, []string{"test", "branch"})
	if err == nil || !strings.Contains(err.Error(), `try "test-branch"`) {
		t.Errorf("unquoted name with a space: got %v, want a suggestion", err)
	}
	if err := cmd.Args(cmd, []string{"test-branch"}); err != nil {
		t.Errorf("one name: %v", err)
	}
}

func TestNotifyRejectsUnknownStatesAndIgnoresOtherPanes(t *testing.T) {
	t.Setenv("TMUX_PANE", "")
	cmd := notifyCmd()
	if err := cmd.RunE(cmd, []string{"bogus"}); err == nil {
		t.Error("want an error for an unknown state")
	}
	// "waiting" is still sent by hooks written by older builds.
	for _, state := range []string{"working", "needs-input", "asked", "done", "waiting"} {
		if err := cmd.RunE(cmd, []string{state}); err != nil {
			t.Errorf("notify %s outside tmux: %v", state, err)
		}
	}
}

func TestFinalMessageAsks(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Chdir(t.TempDir())
	stdin := os.Stdin
	t.Cleanup(func() { os.Stdin = stdin })

	for payload, want := range map[string]bool{
		`{"last_assistant_message":"Should I continue?"}`: true,
		`{"last_assistant_message":"Done."}`:              false,
		`not json`:                                        false,
	} {
		path := filepath.Join(t.TempDir(), "payload")
		if err := os.WriteFile(path, []byte(payload), 0o644); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		os.Stdin = f
		if got := finalMessageAsks(); got != want {
			t.Errorf("finalMessageAsks(%s) = %v, want %v", payload, got, want)
		}
		f.Close()
	}
}

func TestListColumns(t *testing.T) {
	for want, e := range map[string]app.Entry{
		"stopped":  {},
		"running":  {HasSession: true},
		"attached": {HasSession: true, Attached: true},
	} {
		if got := sessionStatus(e); got != want {
			t.Errorf("sessionStatus = %q, want %q", got, want)
		}
	}
	if got := commitCounts(app.TreeRow{}); got != "-" {
		t.Errorf("commitCounts without counts = %q", got)
	}
	if got := commitCounts(app.TreeRow{HasCounts: true, Ahead: 2, Behind: 1}); got != "↑2 ↓1" {
		t.Errorf("commitCounts = %q", got)
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	if got := displayPath(app.Entry{Path: filepath.Join(home, "wt"), HasWorktree: true}); got != "~/wt" {
		t.Errorf("displayPath under home = %q", got)
	}
	if got := displayPath(app.Entry{Path: home + "2"}); got != home+"2 (missing)" {
		t.Errorf("displayPath beside home = %q", got)
	}
}
