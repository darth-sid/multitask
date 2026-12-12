package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/darth-sid/multitask/internal/git"
)

func TestWorkspaceRows(t *testing.T) {
	dir := git.Canon(t.TempDir())
	t.Setenv("MULTITASK_TMUX_SOCKET", "mt-test-no-server")
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	repo := func(path string) string {
		t.Helper()
		root := filepath.Join(dir, path)
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		gitT(t, root, "init", "-q", "-b", "main")
		gitT(t, root, "commit", "-q", "--allow-empty", "-m", "init")
		return root
	}
	// Found through its worktree in the data directory.
	withWorktree := repo("work/api")
	gitT(t, withWorktree, "worktree", "add", "-q", "-b", "feat", filepath.Join(dir, "data", "multitask", "worktrees", "api.feat"))
	// Found as the starting directory.
	start := repo("play/api")

	w, err := NewWorkspace(start)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := w.Rows(false)
	if err != nil {
		t.Fatal(err)
	}
	// Each repo's source folder is listed even with no worktrees.
	if len(rows) != 3 {
		t.Fatalf("got %d rows, want 3: %+v", len(rows), rows)
	}
	if r := rows[0]; r.Heading != "play/api" || !r.IsRoot || r.Repo.Root != start {
		t.Errorf("first row = %+v, want play/api's source folder", r)
	}
	if r := rows[1]; r.Heading != "work/api" || !r.IsRoot || r.Repo.Root != withWorktree {
		t.Errorf("second row = %+v, want work/api's source folder", r)
	}
	if r := rows[2]; r.Heading != "" || r.IsRoot || r.Branch != "feat" || r.Repo.Root != withWorktree {
		t.Errorf("third row = %+v, want work/api's feat", r)
	}

	// A repo stays listed after its last worktree is removed.
	gitT(t, withWorktree, "worktree", "remove", filepath.Join(dir, "data", "multitask", "worktrees", "api.feat"))
	if rows, err = w.Rows(false); err != nil || len(rows) != 2 {
		t.Errorf("after removing the worktree: %+v, %v; want two source folders", rows, err)
	}
}

func TestNewWorkspaceOutsideRepoWithoutSessions(t *testing.T) {
	t.Setenv("MULTITASK_TMUX_SOCKET", "mt-test-no-server")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if _, err := NewWorkspace(t.TempDir()); err == nil {
		t.Error("NewWorkspace outside a repo should fail")
	}
}
