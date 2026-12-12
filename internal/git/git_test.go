package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func gitT(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(cmd.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func newRepo(t *testing.T) string {
	t.Helper()
	root := Canon(t.TempDir())
	gitT(t, root, "init", "-q", "-b", "main")
	gitT(t, root, "commit", "-q", "--allow-empty", "-m", "init")
	return root
}

func TestWorktrees(t *testing.T) {
	root := newRepo(t)
	dir := Canon(t.TempDir())
	feat, detached, gone := filepath.Join(dir, "feat"), filepath.Join(dir, "detached"), filepath.Join(dir, "gone")
	if err := AddWorktree(root, feat, "feat/login", ""); err != nil {
		t.Fatal(err)
	}
	gitT(t, root, "worktree", "add", "-q", "--detach", detached)
	gitT(t, root, "worktree", "add", "-q", "-b", "gone", gone)
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}

	wts, err := Worktrees(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []Worktree{
		{Path: root, Branch: "main"},
		{Path: Canon(feat), Branch: "feat/login"},
		{Path: Canon(detached), Detached: true},
		{Path: gone, Branch: "gone", Prunable: true},
	}
	if len(wts) != len(want) {
		t.Fatalf("got %+v, want %+v", wts, want)
	}
	byPath := map[string]Worktree{}
	for _, wt := range wts {
		byPath[wt.Path] = wt
	}
	for _, w := range want {
		if got := byPath[w.Path]; got != w {
			t.Errorf("got %+v, want %+v", got, w)
		}
	}
}

func TestRepoRootFromLinkedWorktree(t *testing.T) {
	root := newRepo(t)
	wt := filepath.Join(t.TempDir(), "wt")
	if err := AddWorktree(root, wt, "feat", ""); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(wt, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := RepoRoot(sub); err != nil || got != root {
		t.Errorf("RepoRoot(%s) = %q, %v; want %q", sub, got, err, root)
	}
	if _, err := RepoRoot(t.TempDir()); err == nil {
		t.Error("RepoRoot outside a repo should fail")
	}
}

func TestBranchBases(t *testing.T) {
	root := newRepo(t)
	// Dots and slashes in branch names also appear in the config key.
	for branch, base := range map[string]string{"release.1.2": "main", "feat/a.b": "release.1.2"} {
		if err := SetBranchBase(root, branch, base); err != nil {
			t.Fatal(err)
		}
	}
	gitT(t, root, "config", "branch.other.remote", "origin")

	got := BranchBases(root)
	want := map[string]string{"release.1.2": "main", "feat/a.b": "release.1.2"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for b, base := range want {
		if got[b] != base {
			t.Errorf("base of %s = %q, want %q", b, got[b], base)
		}
	}
	if got := BranchBases(newRepo(t)); len(got) != 0 {
		t.Errorf("repo with no bases: got %v", got)
	}
}

func TestAddWorktreeUsesExistingBranch(t *testing.T) {
	root := newRepo(t)
	gitT(t, root, "branch", "existing")
	gitT(t, root, "commit", "-q", "--allow-empty", "-m", "main moves on")
	wt := filepath.Join(t.TempDir(), "wt")
	// The base only applies to new branches; an existing one keeps its commits.
	if err := AddWorktree(root, wt, "existing", "main"); err != nil {
		t.Fatal(err)
	}
	if tips := Tips(root); tips["existing"] == tips["main"] {
		t.Error("existing branch was reset to the base")
	}
	if got := CurrentBranch(wt); got != "existing" {
		t.Errorf("worktree is on %q, want existing", got)
	}
}

func TestDefaultBranch(t *testing.T) {
	root := newRepo(t)
	if got := DefaultBranch(root); got != "main" {
		t.Errorf("DefaultBranch = %q, want main", got)
	}
	gitT(t, root, "branch", "-m", "main", "trunk")
	if got := DefaultBranch(root); got != "" {
		t.Errorf("with no main or master: %q, want none", got)
	}
	gitT(t, root, "branch", "master")
	if got := DefaultBranch(root); got != "master" {
		t.Errorf("DefaultBranch = %q, want master", got)
	}
	// origin's HEAD wins over the conventional names.
	gitT(t, root, "update-ref", "refs/remotes/origin/trunk", "HEAD")
	gitT(t, root, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
	if got := DefaultBranch(root); got != "trunk" {
		t.Errorf("DefaultBranch = %q, want trunk", got)
	}
}
