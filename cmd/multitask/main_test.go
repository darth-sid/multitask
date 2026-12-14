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
