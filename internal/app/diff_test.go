package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/darth-sid/multitask/internal/config"
	"github.com/darth-sid/multitask/internal/git"
)

func TestDiff(t *testing.T) {
	root := git.Canon(t.TempDir())
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitT(t, root, "init", "-q", "-b", "main")
	write("a", "a\n")
	gitT(t, root, "add", ".")
	gitT(t, root, "commit", "-q", "-m", "init")
	gitT(t, root, "checkout", "-q", "-b", "feat")
	write("a", "a\ncommitted\n")
	gitT(t, root, "commit", "-q", "-am", "c1")
	write("a", "a\ncommitted\nwip\n")
	write("untracked", "new\n")

	a := &App{Root: root, Config: config.Config{BaseBranch: "main"}}
	e := Entry{Branch: "feat", Path: root, HasWorktree: true}
	diff := func(parent string) string {
		t.Helper()
		cmd, cleanup, err := a.DiffCommand(e, parent, "--name-status")
		defer cleanup()
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}

	if got, want := diff(""), "M\ta\nA\tuntracked"; got != want {
		t.Errorf("uncommitted diff = %q, want %q", got, want)
	}
	if got := a.Parent([]Entry{e}, "feat"); got != "main" {
		t.Fatalf("Parent = %q, want main", got)
	}
	if got, want := diff("main"), "M\ta\nA\tuntracked"; got != want {
		t.Errorf("diff vs main = %q, want %q", got, want)
	}

	// Untracked files are marked in a copy of the index, never the real one.
	status, err := exec.Command("git", "-C", root, "status", "--porcelain").Output()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(status), " M a\n?? untracked\n"; got != want {
		t.Errorf("status after diff = %q, want %q", got, want)
	}
}
