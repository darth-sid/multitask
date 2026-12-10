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
	if len(rows) != 2 {
		t.Fatalf("got %d rows, want 2: %+v", len(rows), rows)
	}
	if r := rows[0]; r.Heading != "play/api" || !r.Empty || r.Repo.Root != start {
		t.Errorf("first row = %+v, want a placeholder for play/api", r)
	}
	if r := rows[1]; r.Heading != "work/api" || r.Empty || r.Branch != "feat" || r.Repo.Root != withWorktree {
		t.Errorf("second row = %+v, want work/api's feat", r)
	}

	// A repo stays listed after its last worktree is removed.
	gitT(t, withWorktree, "worktree", "remove", filepath.Join(dir, "data", "multitask", "worktrees", "api.feat"))
	if rows, err = w.Rows(false); err != nil || len(rows) != 2 || !rows[1].Empty {
		t.Errorf("after removing the worktree: %+v, %v; want two placeholders", rows, err)
	}
}
