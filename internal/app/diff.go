package app

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/darth-sid/multitask/internal/git"
)

// DiffCommand returns a git diff of e's worktree, untracked files included:
// against parent's merge-base with the branch, so it shows all of the
// branch's work, or against HEAD when parent is "" (uncommitted changes only).
// Call cleanup once the command has finished.
func (a *App) DiffCommand(e Entry, parent string, extra ...string) (*exec.Cmd, func(), error) {
	if !e.HasWorktree {
		return nil, func() {}, fmt.Errorf("worktree %s is missing", e.Path)
	}
	args := []string{"HEAD"}
	if parent != "" {
		args = []string{"--merge-base", parent}
	}
	return git.DiffCommand(e.Path, append(args, extra...)...)
}

// DiffText renders a colored diff for display: a file summary of the given
// width, then the patch.
func (a *App) DiffText(e Entry, parent string, width int) (string, error) {
	cmd, cleanup, err := a.DiffCommand(e, parent,
		"--color=always", "--no-ext-diff", fmt.Sprintf("--stat=%d", max(width, 20)), "--patch")
	defer cleanup()
	if err != nil {
		return "", err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if msg := strings.TrimSpace(stderr.String()); errors.As(err, &exitErr) && msg != "" {
			return "", errors.New(msg)
		}
		return "", err
	}
	return string(out), nil
}
