package git

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

func run(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", args[0], msg)
	}
	return strings.TrimRight(string(out), "\n"), nil
}

// RepoRoot returns the main worktree's root, even when dir is inside a linked worktree.
func RepoRoot(dir string) (string, error) {
	common, err := run(dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", errors.New("not inside a git repository")
	}
	if filepath.Base(common) != ".git" {
		return "", errors.New("bare repositories are not supported")
	}
	return Canon(filepath.Dir(common)), nil
}

// Canon resolves symlinks so paths from git, tmux and the OS compare equal
// (e.g. /var vs /private/var on macOS).
func Canon(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return resolved
	}
	return filepath.Clean(p)
}

type Worktree struct {
	Path     string
	Branch   string
	Detached bool
	Prunable bool
}

func Worktrees(repo string) ([]Worktree, error) {
	out, err := run(repo, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var wts []Worktree
	var cur *Worktree
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		key, val, _ := strings.Cut(sc.Text(), " ")
		switch key {
		case "worktree":
			wts = append(wts, Worktree{Path: Canon(val)})
			cur = &wts[len(wts)-1]
		case "branch":
			cur.Branch = strings.TrimPrefix(val, "refs/heads/")
		case "detached":
			cur.Detached = true
		case "prunable":
			cur.Prunable = true
		}
	}
	return wts, nil
}

func BranchExists(repo, branch string) bool {
	_, err := run(repo, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil
}

// AddWorktree checks out branch at path, creating it from base when it doesn't exist.
func AddWorktree(repo, path, branch, base string) error {
	args := []string{"worktree", "add"}
	if BranchExists(repo, branch) {
		args = append(args, path, branch)
	} else {
		args = append(args, "-b", branch, path)
		if base != "" {
			args = append(args, base)
		}
	}
	_, err := run(repo, args...)
	return err
}

func RemoveWorktree(repo, path string, force bool) error {
	args := []string{"worktree", "remove", path}
	if force {
		args = append(args, "--force")
	}
	_, err := run(repo, args...)
	return err
}

func Prune(repo string) error {
	_, err := run(repo, "worktree", "prune")
	return err
}

func DeleteBranch(repo, branch string, force bool) error {
	flag := "-d"
	if force {
		flag = "-D"
	}
	_, err := run(repo, "branch", flag, branch)
	return err
}

func IsDirty(path string) (bool, error) {
	out, err := run(path, "status", "--porcelain")
	if err != nil {
		return false, err
	}
	return out != "", nil
}

// Branches lists ref short names under the given prefixes (e.g. refs/heads).
func Branches(repo string, prefixes ...string) ([]string, error) {
	out, err := run(repo, append([]string{"for-each-ref", "--format=%(refname:short)"}, prefixes...)...)
	if err != nil || out == "" {
		return nil, err
	}
	return strings.Split(out, "\n"), nil
}
