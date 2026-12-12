package main

import (
	"os"
	"path/filepath"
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
	home, _, err := root.Find([]string{"home"})
	if err != nil || !home.Hidden {
		t.Errorf("home should stay as a hidden alias for existing key bindings: %v, hidden=%v", err, home != nil && home.Hidden)
	}
}
