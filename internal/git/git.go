package git

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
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

// ValidBranchName also rejects shorthands such as "@{-1}", which git accepts by
// expanding them to another name.
func ValidBranchName(repo, name string) bool {
	out, err := run(repo, "check-ref-format", "--branch", name)
	return err == nil && out == name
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

// LocalBranches lists full branch names. Unlike refname:short, they stay
// unprefixed when a remote ref has the same name.
func LocalBranches(repo string) ([]string, error) {
	out, err := run(repo, "for-each-ref", "--format=%(refname:lstrip=2)", "refs/heads")
	if err != nil || out == "" {
		return nil, err
	}
	return strings.Split(out, "\n"), nil
}

const baseKey = "multitask-base"

// SetBranchBase records the ref a branch was created from, in the repo's git
// config next to the branch's other settings.
func SetBranchBase(repo, branch, base string) error {
	_, err := run(repo, "config", "branch."+branch+"."+baseKey, base)
	return err
}

// BranchBases returns every recorded branch base, keyed by branch.
func BranchBases(repo string) map[string]string {
	out, err := run(repo, "config", "--get-regexp", `^branch\..*\.`+baseKey+`$`)
	bases := map[string]string{}
	if err != nil {
		return bases
	}
	for _, line := range strings.Split(out, "\n") {
		key, val, _ := strings.Cut(line, " ")
		branch := strings.TrimSuffix(strings.TrimPrefix(key, "branch."), "."+baseKey)
		bases[branch] = val
	}
	return bases
}

// CurrentBranch is the branch checked out in dir, or "" when detached.
func CurrentBranch(dir string) string {
	out, err := run(dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return ""
	}
	return out
}

// Tips maps each local branch to its commit.
func Tips(repo string) map[string]string {
	out, err := run(repo, "for-each-ref", "--format=%(refname:short) %(objectname)", "refs/heads")
	tips := map[string]string{}
	if err != nil {
		return tips
	}
	for _, line := range strings.Split(out, "\n") {
		if name, sha, ok := strings.Cut(line, " "); ok {
			tips[name] = sha
		}
	}
	return tips
}

// MergedInto lists local branches whose tips are ancestors of ref.
func MergedInto(repo, ref string) []string {
	out, err := run(repo, "branch", "--format=%(refname:short)", "--merged", ref)
	if err != nil || out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

// AheadBehind counts commits on branch but not base, and on base but not branch.
func AheadBehind(repo, branch, base string) (ahead, behind int, err error) {
	out, err := run(repo, "rev-list", "--left-right", "--count", branch+"..."+base)
	if err != nil {
		return 0, 0, err
	}
	_, err = fmt.Sscanf(out, "%d %d", &ahead, &behind)
	return ahead, behind, err
}

// RefExists reports whether ref resolves to a commit.
func RefExists(repo, ref string) bool {
	_, err := run(repo, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	return err == nil
}

// HeadReferenced reports whether some ref holds the commit checked out in dir.
func HeadReferenced(dir string) bool {
	out, err := run(dir, "for-each-ref", "--count=1", "--contains", "HEAD")
	return err == nil && out != ""
}

// BranchMerged applies the test `git branch -d` does: merged into the branch's
// upstream if it has one, else into HEAD.
func BranchMerged(repo, branch string) bool {
	target := branch + "@{upstream}"
	if !RefExists(repo, target) {
		target = "HEAD"
	}
	_, err := run(repo, "merge-base", "--is-ancestor", "refs/heads/"+branch, target)
	return err == nil
}

// DiffCommand returns `git diff args...` run in the worktree at dir, with
// untracked files shown as new files. They are marked intent-to-add in a
// throwaway copy of the index, so the worktree's own index is never touched.
// Call cleanup once the command has finished.
func DiffCommand(dir string, args ...string) (cmd *exec.Cmd, cleanup func(), err error) {
	cleanup = func() {}
	cmd = exec.Command("git", append([]string{"-C", dir, "diff"}, args...)...)
	index, err := run(dir, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return nil, cleanup, err
	}
	data, err := os.ReadFile(index)
	if err != nil {
		// No index yet: diffing without untracked files beats failing.
		return cmd, cleanup, nil
	}
	tmp, err := os.CreateTemp("", "multitask-index-*")
	if err != nil {
		return nil, cleanup, err
	}
	cleanup = func() { os.Remove(tmp.Name()) }
	_, werr := tmp.Write(data)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		cleanup()
		return nil, func() {}, werr
	}
	env := append(os.Environ(), "GIT_INDEX_FILE="+tmp.Name())
	add := exec.Command("git", "-C", dir, "add", "--intent-to-add", "--", ".")
	add.Env = env
	if out, err := add.CombinedOutput(); err != nil {
		cleanup()
		return nil, func() {}, fmt.Errorf("git add -N: %s", strings.TrimSpace(string(out)))
	}
	cmd.Env = env
	return cmd, cleanup, nil
}

// DefaultBranch is the repo's usual trunk: origin's HEAD if it has a local
// branch, else main or master, else "".
func DefaultBranch(repo string) string {
	if out, err := run(repo, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if b := strings.TrimPrefix(out, "origin/"); BranchExists(repo, b) {
			return b
		}
	}
	for _, b := range Trunks {
		if BranchExists(repo, b) {
			return b
		}
	}
	return ""
}

// Trunks never have a parent branch.
var Trunks = []string{"main", "master"}
