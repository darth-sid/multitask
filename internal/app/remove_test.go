package app

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/darth-sid/multitask/internal/git"
	"github.com/darth-sid/multitask/internal/tmux"
)

// newRemoveApp is a repo with no tmux server, and a helper adding worktrees to it.
func newRemoveApp(t *testing.T) (*App, func(dir string, args ...string) string) {
	t.Helper()
	t.Setenv("MULTITASK_TMUX_SOCKET", "mt-test-no-server")
	root := git.Canon(t.TempDir())
	gitT(t, root, "init", "-q", "-b", "main")
	gitT(t, root, "commit", "-q", "--allow-empty", "-m", "init")
	parent := git.Canon(t.TempDir())
	add := func(dir string, args ...string) string {
		path := filepath.Join(parent, dir)
		gitT(t, root, append([]string{"worktree", "add", "-q", path}, args...)...)
		return path
	}
	return &App{Root: root, Name: "repo", Tmux: tmux.New()}, add
}

func TestFindDoesNotConfuseLookalikeBranches(t *testing.T) {
	a, add := newRemoveApp(t)
	add("feat-login", "-b", "feat/login")
	gitT(t, a.Root, "branch", "feat-login")
	// Neither the slug nor the directory name may stand in for a real branch.
	if e, err := a.Find("feat-login"); err == nil {
		t.Errorf("Find(feat-login) = %s, want an error", e.Branch)
	}
	gitT(t, a.Root, "branch", "-D", "feat-login")
	if e, err := a.Find("feat-login"); err != nil || e.Branch != "feat/login" {
		t.Errorf("Find(feat-login) = %q, %v; want feat/login", e.Branch, err)
	}

	add("x", "-b", "fix/a")
	add("y", "-b", "fix.a")
	if e, err := a.Find("fix-a"); err == nil {
		t.Errorf("Find(fix-a) = %s, want it refused as ambiguous", e.Branch)
	}
}

func TestRemoveRefusesBeforeTouchingAnything(t *testing.T) {
	a, add := newRemoveApp(t)

	unmerged := add("unmerged", "-b", "unmerged")
	gitT(t, unmerged, "commit", "-q", "--allow-empty", "-m", "work")

	detached := add("detached", "--detach")
	gitT(t, detached, "commit", "-q", "--allow-empty", "-m", "orphan")

	for _, c := range []struct {
		name string
		opts RemoveOpts
	}{
		{"unmerged", RemoveOpts{DeleteBranch: true}},
		{"detached", RemoveOpts{}},
	} {
		e, err := a.Find(c.name)
		if err != nil {
			t.Fatal(err)
		}
		var unsafe *UnsafeError
		if err := a.Remove(e, c.opts); !errors.As(err, &unsafe) {
			t.Errorf("Remove(%s) = %v, want a refusal that forcing overrides", c.name, err)
		}
		if _, err := os.Stat(e.Path); err != nil {
			t.Fatalf("Remove(%s) took the worktree anyway: %v", c.name, err)
		}
		c.opts.Force = true
		if err := a.Remove(e, c.opts); err != nil {
			t.Errorf("forced Remove(%s): %v", c.name, err)
		}
	}
	if exec.Command("git", "-C", a.Root, "show-ref", "--verify", "--quiet", "refs/heads/unmerged").Run() == nil {
		t.Error("forced removal with -D should delete the branch")
	}

	// Forcing accepts every loss, so the refusal must name them all.
	both := add("both", "-b", "both")
	gitT(t, both, "commit", "-q", "--allow-empty", "-m", "work")
	if err := os.WriteFile(filepath.Join(both, "new"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := a.Find("both")
	if err != nil {
		t.Fatal(err)
	}
	err = a.Remove(b, RemoveOpts{DeleteBranch: true})
	for _, want := range []string{"uncommitted", "merged"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Remove(both) = %v, want it to mention %q", err, want)
		}
	}

	// Detached at a commit a branch holds loses nothing.
	add("clean", "--detach")
	e, err := a.Find("clean")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Remove(e, RemoveOpts{}); err != nil {
		t.Errorf("Remove(clean): %v", err)
	}
}
