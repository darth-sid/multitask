package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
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

func TestValidBranchName(t *testing.T) {
	root := newRepo(t)
	for name, want := range map[string]bool{
		"feat/a.b": true,
		"a b":      false,
		"a..b":     false,
		"-x":       false,
		"@{-1}":    false,
	} {
		if got := ValidBranchName(root, name); got != want {
			t.Errorf("ValidBranchName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestRemovingWorktreeAndBranchNeedsForceForUnsavedWork(t *testing.T) {
	root := newRepo(t)
	wt := filepath.Join(t.TempDir(), "wt")
	if err := AddWorktree(root, wt, "feat", ""); err != nil {
		t.Fatal(err)
	}
	gitT(t, wt, "commit", "-q", "--allow-empty", "-m", "work")
	if dirty, err := IsDirty(wt); err != nil || dirty {
		t.Errorf("clean worktree: IsDirty = %v, %v", dirty, err)
	}
	if err := os.WriteFile(filepath.Join(wt, "new"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if dirty, err := IsDirty(wt); err != nil || !dirty {
		t.Errorf("untracked file: IsDirty = %v, %v", dirty, err)
	}

	if err := RemoveWorktree(root, wt, false); err == nil {
		t.Error("removing a dirty worktree without force should fail")
	}
	if err := RemoveWorktree(root, wt, true); err != nil {
		t.Fatal(err)
	}
	if err := DeleteBranch(root, "feat", false); err == nil {
		t.Error("deleting an unmerged branch without force should fail")
	}
	if err := DeleteBranch(root, "feat", true); err != nil {
		t.Fatal(err)
	}
	if BranchExists(root, "feat") {
		t.Error("branch still exists")
	}
}

func TestAheadBehindAndMerged(t *testing.T) {
	root := newRepo(t)
	gitT(t, root, "branch", "old")
	gitT(t, root, "checkout", "-q", "-b", "feat")
	gitT(t, root, "commit", "-q", "--allow-empty", "-m", "on feat")
	gitT(t, root, "checkout", "-q", "main")
	gitT(t, root, "commit", "-q", "--allow-empty", "-m", "on main 1")
	gitT(t, root, "commit", "-q", "--allow-empty", "-m", "on main 2")

	if ahead, behind, err := AheadBehind(root, "feat", "main"); err != nil || ahead != 1 || behind != 2 {
		t.Errorf("AheadBehind = %d, %d, %v; want 1, 2", ahead, behind, err)
	}
	merged := MergedInto(root, "main")
	if !slices.Contains(merged, "old") || slices.Contains(merged, "feat") {
		t.Errorf("MergedInto(main) = %v", merged)
	}
	if !BranchMerged(root, "old") || BranchMerged(root, "feat") {
		t.Error("without an upstream, merged means merged into HEAD")
	}
	gitT(t, root, "branch", "--set-upstream-to=feat", "old")
	gitT(t, root, "branch", "-f", "old", "main")
	if BranchMerged(root, "old") {
		t.Error("with an upstream, merged means merged into the upstream")
	}
}

func TestHeadReferenced(t *testing.T) {
	root := newRepo(t)
	if !HeadReferenced(root) {
		t.Error("a branch holds HEAD")
	}
	gitT(t, root, "checkout", "-q", "--detach")
	gitT(t, root, "commit", "-q", "--allow-empty", "-m", "orphan")
	if HeadReferenced(root) {
		t.Error("no ref holds a commit made on a detached HEAD")
	}
}

func TestDiffCommandShowsUntrackedWithoutTouchingIndex(t *testing.T) {
	root := newRepo(t)
	if err := os.WriteFile(filepath.Join(root, "new"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Empty commits leave no index file, and DiffCommand skips untracked files without one.
	gitT(t, root, "read-tree", "HEAD")
	cmd, cleanup, err := DiffCommand(root)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	out, err := cmd.Output()
	if err != nil || !strings.Contains(string(out), "+hello") {
		t.Errorf("diff = %q, %v; want the untracked file", out, err)
	}
	if status, err := run(root, "status", "--porcelain"); err != nil || status != "?? new" {
		t.Errorf("status = %q, %v; want the file still untracked", status, err)
	}
}
