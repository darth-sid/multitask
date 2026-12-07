package app

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/darth-sid/multitask/internal/config"
	"github.com/darth-sid/multitask/internal/git"
)

func gitT(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(cmd.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestTree(t *testing.T) {
	root := git.Canon(t.TempDir())
	gitT(t, root, "init", "-q", "-b", "main")
	commit := func(msg string) { gitT(t, root, "commit", "-q", "--allow-empty", "-m", msg) }
	commit("init")

	// auth is recorded as cut from main; auth-tests from auth.
	gitT(t, root, "checkout", "-q", "-b", "auth")
	commit("a1")
	commit("a2")
	gitT(t, root, "config", "branch.auth.multitask-base", "main")
	gitT(t, root, "checkout", "-q", "-b", "auth-tests")
	commit("t1")
	gitT(t, root, "config", "branch.auth-tests.multitask-base", "auth")
	// manual has no record, so its parent is inferred from history.
	gitT(t, root, "checkout", "-q", "-b", "manual", "auth")
	commit("m1")
	// fresh sits at main's tip, which must not make it main's parent or child.
	gitT(t, root, "checkout", "-q", "main")
	gitT(t, root, "branch", "fresh")
	commit("main moves on")

	a := &App{Root: root, Config: config.Config{}}
	entries := []Entry{{Branch: "manual"}, {Branch: "fresh"}, {Branch: "auth-tests"}, {Branch: "auth"}, {Branch: "(detached)"}}
	var got []string
	for _, r := range a.Tree(entries) {
		line := r.Prefix + r.Branch
		if r.Group != "" {
			line = "[" + r.Group + "] " + line
		}
		if r.HasCounts {
			line += fmt.Sprintf(" +%d -%d", r.Ahead, r.Behind)
		}
		got = append(got, line)
	}
	want := strings.Join([]string{
		"[main] ├─ fresh +0 -1",
		"└─ auth +2 -1",
		"   ├─ manual +1 -0",
		"   └─ auth-tests +1 -0",
		"[(no branch)] └─ (detached)",
	}, "\n")
	if strings.Join(got, "\n") != want {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), want)
	}
}

func treeLines(a *App, entries []Entry) string {
	var got []string
	for _, r := range a.Tree(entries) {
		line := r.Prefix + r.Branch
		if r.Group != "" {
			line = "[" + r.Group + "] " + line
		}
		got = append(got, line)
	}
	return strings.Join(got, "\n")
}

func TestTreeStaleRecordedBase(t *testing.T) {
	root := git.Canon(t.TempDir())
	gitT(t, root, "init", "-q", "-b", "main")
	gitT(t, root, "commit", "-q", "--allow-empty", "-m", "init")
	gitT(t, root, "checkout", "-q", "-b", "feat")
	gitT(t, root, "commit", "-q", "--allow-empty", "-m", "f1")
	// The recorded base was deleted, so the parent is inferred from history.
	gitT(t, root, "config", "branch.feat.multitask-base", "deleted")
	gitT(t, root, "checkout", "-q", "main")

	a := &App{Root: root}
	entries := []Entry{{Branch: "feat"}}
	if got := a.Parent(entries, "feat"); got != "main" {
		t.Errorf("Parent = %q, want main", got)
	}
	if got, want := treeLines(a, entries), "[main] └─ feat"; got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestTreeRecordedBaseCycle(t *testing.T) {
	root := git.Canon(t.TempDir())
	gitT(t, root, "init", "-q", "-b", "main")
	gitT(t, root, "commit", "-q", "--allow-empty", "-m", "init")
	gitT(t, root, "branch", "a")
	gitT(t, root, "branch", "b")
	gitT(t, root, "config", "branch.a.multitask-base", "b")
	gitT(t, root, "config", "branch.b.multitask-base", "a")

	a := &App{Root: root}
	got := treeLines(a, []Entry{{Branch: "a"}, {Branch: "b"}})
	if want := "[b] └─ a\n   └─ b"; got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
