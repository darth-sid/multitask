package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/darth-sid/multitask/internal/config"
	"github.com/darth-sid/multitask/internal/git"
	"github.com/darth-sid/multitask/internal/tmux"
)

func TestParentRules(t *testing.T) {
	root := git.Canon(t.TempDir())
	commit := func() { gitT(t, root, "commit", "-q", "--allow-empty", "-m", "c") }
	gitT(t, root, "init", "-q", "-b", "main")
	commit()
	gitT(t, root, "branch", "old")
	commit()
	gitT(t, root, "checkout", "-q", "-b", "develop")
	commit()
	gitT(t, root, "checkout", "-q", "-b", "feat")
	commit()
	gitT(t, root, "checkout", "-q", "develop")

	a := &App{Root: root}
	// develop is checked out in the source folder; old is open elsewhere.
	entries := []Entry{{Branch: "develop", IsRoot: true}, {Branch: "feat"}, {Branch: "old"}}
	for branch, want := range map[string]string{
		"main":    "", // trunks have no parent, even with an older branch open
		"old":     "main",
		"develop": "main", // main isn't open anywhere, but is still a candidate
		"feat":    "develop",
	} {
		if got := a.Parent(entries, branch); got != want {
			t.Errorf("Parent(%s) = %q, want %q", branch, got, want)
		}
	}

	// A configured base branch is the default, and so has no fallback parent.
	gitT(t, root, "branch", "release", "main")
	a = &App{Root: root, Config: config.Config{BaseBranch: "release"}}
	if got := a.Parent([]Entry{{Branch: "release"}}, "release"); got != "" {
		t.Errorf("Parent(release) = %q, want none", got)
	}
}

func TestTreeNestsUnderSourceFolder(t *testing.T) {
	root := git.Canon(t.TempDir())
	gitT(t, root, "init", "-q", "-b", "main")
	gitT(t, root, "commit", "-q", "--allow-empty", "-m", "init")
	gitT(t, root, "branch", "feat")
	gitT(t, root, "config", "branch.feat.multitask-base", "main")

	a := &App{Root: root}
	entries := []Entry{{Branch: "main", IsRoot: true}, {Branch: "feat"}, {Branch: "(detached)"}}
	want := "└─ main\n   └─ feat\n[(no branch)] └─ (detached)"
	if got := treeLines(a, entries); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestListPinsSourceFolder(t *testing.T) {
	t.Setenv("MULTITASK_TMUX_SOCKET", "mt-test-no-server")
	root := git.Canon(t.TempDir())
	gitT(t, root, "init", "-q", "-b", "main")
	gitT(t, root, "commit", "-q", "--allow-empty", "-m", "init")
	wt := filepath.Join(git.Canon(t.TempDir()), "a")
	gitT(t, root, "worktree", "add", "-q", "-b", "a", wt)

	a := &App{Root: root, Name: "repo", Tmux: tmux.New()}
	entries, err := a.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || !entries[0].IsRoot || entries[0].Branch != "main" || entries[0].Path != root {
		t.Fatalf("entries = %+v, want the source folder first", entries)
	}
	if entries[0].Session != "repo/@root" || entries[1].Session != "repo/a" {
		t.Errorf("sessions = %q, %q", entries[0].Session, entries[1].Session)
	}
	if !entries[0].HasWorktree {
		t.Error("the source folder should count as present")
	}

	// Switching branches changes the label, not the session.
	gitT(t, root, "checkout", "-q", "-b", "other")
	if entries, err = a.List(); err != nil || entries[0].Branch != "other" || entries[0].Session != "repo/@root" {
		t.Errorf("after switching: %+v, %v", entries[0], err)
	}
}

func TestRemoveNeverTouchesSourceFolder(t *testing.T) {
	a := &App{}
	e := Entry{Branch: "main", Path: "/repo", IsRoot: true, HasWorktree: true}
	if err := a.Remove(e, RemoveOpts{DeleteBranch: true}); err == nil {
		t.Error("deleting the source folder's branch should be refused")
	}
	if err := a.Remove(e, RemoveOpts{Force: true}); err == nil {
		t.Error("with no session there is nothing to stop")
	}
}

func TestCheckRemove(t *testing.T) {
	root := Entry{IsRoot: true, HasSession: true}
	for _, c := range []struct {
		e    Entry
		opts RemoveOpts
		want error
	}{
		{root, RemoveOpts{DeleteBranch: true}, ErrKeepRootBranch},
		{Entry{IsRoot: true}, RemoveOpts{}, ErrNoRootSession},
		{root, RemoveOpts{Force: true}, nil},
		{Entry{Branch: "feat"}, RemoveOpts{DeleteBranch: true}, nil},
	} {
		if got := (&App{Root: t.TempDir()}).CheckRemove(c.e, c.opts); got != c.want {
			t.Errorf("CheckRemove(%+v, %+v) = %v, want %v", c.e, c.opts, got, c.want)
		}
	}
}

func TestCreateReturnsCanonicalPath(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	const socket = "mt-test-create"
	t.Setenv("MULTITASK_TMUX_SOCKET", socket)
	t.Cleanup(func() { exec.Command("tmux", "-L", socket, "kill-server").Run() })

	tmp := t.TempDir() // a symlinked path on macOS (/var -> /private/var)
	root := git.Canon(tmp)
	gitT(t, root, "init", "-q", "-b", "main")
	gitT(t, root, "commit", "-q", "--allow-empty", "-m", "init")
	cfg := config.Default()
	cfg.WorktreeDir = filepath.Join(tmp, "wt", "{branch}")
	cfg.DefaultAgent = config.AgentNone

	a := &App{Root: root, Name: "repo", Config: cfg, Tmux: tmux.New()}
	e, err := a.Create(CreateOpts{Branch: "feat"})
	if err != nil {
		t.Fatal(err)
	}
	if want := git.Canon(filepath.Join(tmp, "wt", "feat")); e.Path != want {
		t.Errorf("Path = %q, want %q", e.Path, want)
	}
}

func TestCreateRefusesBadBranchNames(t *testing.T) {
	const socket = "mt-test-refuse"
	t.Setenv("MULTITASK_TMUX_SOCKET", socket)
	t.Cleanup(func() { exec.Command("tmux", "-L", socket, "kill-server").Run() })

	root := git.Canon(t.TempDir())
	gitT(t, root, "init", "-q", "-b", "main")
	gitT(t, root, "commit", "-q", "--allow-empty", "-m", "init")
	dir := filepath.Join(t.TempDir(), "wt")
	cfg := config.Default()
	cfg.WorktreeDir = filepath.Join(dir, "{branch}")
	cfg.DefaultAgent = config.AgentNone
	a := &App{Root: root, Name: "repo", Config: cfg, Tmux: tmux.New()}

	for _, name := range []string{"test branch", "a..b", "-x", ".x", "x.lock", "x/", "a:b", "@{-1}", "HEAD"} {
		if _, err := a.Create(CreateOpts{Branch: name}); err == nil {
			t.Errorf("Create(%q) should be refused", name)
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("a refused name left %s behind", dir)
	}
	for _, name := range []string{"test-branch", "feat/a.b", "fix_1"} {
		if err := a.CheckBranchName(name); err != nil {
			t.Errorf("CheckBranchName(%q) = %v", name, err)
		}
	}
}

func TestCreateRefusesLookalikesAndUnusedBase(t *testing.T) {
	root := git.Canon(t.TempDir())
	gitT(t, root, "init", "-q", "-b", "main")
	gitT(t, root, "commit", "-q", "--allow-empty", "-m", "init")
	gitT(t, root, "branch", "feat")
	gitT(t, root, "update-ref", "refs/remotes/origin/topic", "HEAD")
	dir := filepath.Join(t.TempDir(), "wt")
	cfg := config.Default()
	cfg.WorktreeDir = filepath.Join(dir, "{branch}")
	a := &App{Root: root, Name: "repo", Config: cfg}

	for _, opts := range []CreateOpts{
		{Branch: "Feat"},
		{Branch: "origin/topic"},
		{Branch: "feat", Base: "main"},
	} {
		if _, err := a.Create(opts); err == nil {
			t.Errorf("Create(%+v) should be refused", opts)
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("a refused create left %s behind", dir)
	}

	// An existing branch stays usable, even one named like a remote ref.
	gitT(t, root, "branch", "origin/topic")
	for _, name := range []string{"feat", "origin/topic", "topic"} {
		if err := a.CheckBranchName(name); err != nil {
			t.Errorf("CheckBranchName(%q) = %v", name, err)
		}
	}
}
