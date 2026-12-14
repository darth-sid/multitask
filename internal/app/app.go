package app

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/darth-sid/multitask/internal/config"
	"github.com/darth-sid/multitask/internal/git"
	"github.com/darth-sid/multitask/internal/tmux"
)

type App struct {
	Root   string
	Name   string
	Config config.Config
	Tmux   *tmux.Client
}

func Load(dir string) (*App, error) {
	root, err := git.RepoRoot(dir)
	if err != nil {
		return nil, err
	}
	cfg, err := config.Load(root)
	if err != nil {
		return nil, err
	}
	return &App{Root: root, Name: filepath.Base(root), Config: cfg, Tmux: tmux.New()}, nil
}

// Entry joins a worktree with its tmux session. Either side may be missing:
// a worktree with no session (e.g. after a reboot) or a session whose
// worktree was deleted out from under it.
type Entry struct {
	Branch      string
	Path        string
	Session     string
	HasSession  bool
	HasWorktree bool
	// IsRoot marks the repo's source folder, whatever branch it has checked out.
	IsRoot   bool
	Agent    string
	State    State
	Since    time.Time
	Attached bool
	Dirty    bool
}

func (a *App) SessionName(branch string) string {
	return config.Slug(a.Name) + "/" + config.Slug(branch)
}

// rootSuffix can't collide with a branch's slug, which never contains '@'. The
// source folder's session name leaves the branch out because it can change.
const rootSuffix = "@root"

func (a *App) defaultSession(e Entry) string {
	if e.IsRoot {
		return config.Slug(a.Name) + "/" + rootSuffix
	}
	return a.SessionName(e.Branch)
}

// qualifiedName tells apart repos whose folders share a name.
func (a *App) qualifiedName() string {
	return filepath.Base(filepath.Dir(a.Root)) + "-" + a.Name
}

// newSessionName is defaultSession unless another repo's session already has it.
func (a *App) newSessionName(e Entry) (string, error) {
	name := a.defaultSession(e)
	suffix := config.Slug(e.Branch)
	if e.IsRoot {
		suffix = rootSuffix
	}
	sessions, err := a.Tmux.ManagedSessions()
	if err != nil {
		return "", err
	}
	for _, s := range sessions {
		if s.Name == name && git.Canon(s.Repo) != a.Root {
			return config.Slug(a.qualifiedName()) + "/" + suffix, nil
		}
	}
	return name, nil
}

// newWorktreePath avoids a directory taken by a same-named repo.
func (a *App) newWorktreePath(branch string) (string, error) {
	path, err := a.Config.WorktreePath(a.Root, a.Name, branch)
	if err != nil {
		return "", err
	}
	if root, err := git.RepoRoot(path); err == nil && root != a.Root {
		return a.Config.WorktreePath(a.Root, a.qualifiedName(), branch)
	}
	return path, nil
}

func (a *App) List() ([]Entry, error) {
	wts, err := git.Worktrees(a.Root)
	if err != nil {
		return nil, err
	}
	sessions, err := a.Tmux.ManagedSessions()
	if err != nil {
		return nil, err
	}
	return a.join(wts, sessions), nil
}

// entries is List for callers that already have the sessions.
func (a *App) entries(sessions []tmux.Session) ([]Entry, error) {
	wts, err := git.Worktrees(a.Root)
	if err != nil {
		return nil, err
	}
	return a.join(wts, sessions), nil
}

func (a *App) join(wts []git.Worktree, sessions []tmux.Session) []Entry {
	now := time.Now()
	byPath := map[string]*Entry{}
	var entries []*Entry
	for _, wt := range wts {
		e := &Entry{Branch: wt.Branch, Path: wt.Path, HasWorktree: !wt.Prunable, IsRoot: wt.Path == a.Root}
		if wt.Detached {
			e.Branch = "(detached)"
		}
		if e.HasWorktree {
			e.Dirty, _ = git.IsDirty(wt.Path)
		}
		byPath[wt.Path] = e
		entries = append(entries, e)
	}

	for _, s := range sessions {
		if git.Canon(s.Repo) != a.Root {
			continue
		}
		e, ok := byPath[git.Canon(s.Worktree)]
		if !ok {
			e = &Entry{Branch: s.Branch, Path: s.Worktree}
			entries = append(entries, e)
		}
		e.Session = s.Name
		e.HasSession = true
		e.Agent = s.Agent
		e.Attached = s.Attached
		e.State, e.Since = ResolveState(s, now, a.Config.Quiet())
		// A state reported by hooks outlives the agent if it exits or crashes;
		// clear it so a manually restarted agent falls back to activity.
		if e.State == StateExited && s.State != "" {
			_ = a.Tmux.ClearState(s.Name)
		}
	}

	sort.Slice(entries, func(i, j int) bool { return less(entries[i], entries[j]) })
	out := make([]Entry, len(entries))
	for i, e := range entries {
		if e.Session == "" {
			e.Session = a.defaultSession(*e)
		}
		out[i] = *e
	}
	return out
}

// less pins the source folder, then puts sessions needing attention first,
// longest-waiting at the top.
func less(a, b *Entry) bool {
	if a.IsRoot != b.IsRoot {
		return a.IsRoot
	}
	if ra, rb := a.State.Rank(), b.State.Rank(); ra != rb {
		return ra < rb
	}
	if a.State.NeedsAttention() && !a.Since.Equal(b.Since) {
		return a.Since.Before(b.Since)
	}
	return a.Branch < b.Branch
}

// Find matches a branch name, session name, worktree directory name or slugged
// branch name. A branch's exact name only ever means that branch: "feat-login"
// is also the slug of "feat/login".
func (a *App) Find(name string) (Entry, error) {
	entries, err := a.List()
	if err != nil {
		return Entry{}, err
	}
	for i, matches := range []func(Entry) bool{
		func(e Entry) bool { return e.Branch == name },
		func(e Entry) bool { return e.Session == name },
		func(e Entry) bool { return filepath.Base(e.Path) == name },
		func(e Entry) bool { return config.Slug(e.Branch) == name },
	} {
		var found []Entry
		for _, e := range entries {
			if matches(e) {
				found = append(found, e)
			}
		}
		switch {
		case len(found) == 1:
			return found[0], nil
		case len(found) > 1:
			paths := make([]string, len(found))
			for j, e := range found {
				paths[j] = filepath.Base(e.Path)
			}
			return Entry{}, fmt.Errorf("%q matches several worktrees, name one of: %s", name, strings.Join(paths, ", "))
		case i == 0 && git.BranchExists(a.Root, name):
			return Entry{}, fmt.Errorf("branch %q has no worktree or session", name)
		}
	}
	return Entry{}, fmt.Errorf("no worktree or session matching %q", name)
}

type CreateOpts struct {
	Branch string
	Base   string
	Agent  string
	Output io.Writer
}

// CheckBranchName refuses a name before anything is created for it.
func (a *App) CheckBranchName(name string) error {
	if git.ValidBranchName(a.Root, name) {
		return a.checkLookalike(name)
	}
	if dashed := strings.Join(strings.Fields(name), "-"); dashed != name && git.ValidBranchName(a.Root, dashed) {
		return fmt.Errorf("branch names can't contain spaces: try %q", dashed)
	}
	return fmt.Errorf(`%q isn't a valid branch name: avoid "..", ~^:?*[\ and a leading "-" or "."`, name)
}

// checkLookalike refuses a new name that would be taken for an existing ref. On
// a case-insensitive filesystem, git checks out "feat" for "Feat".
func (a *App) checkLookalike(name string) error {
	branches, err := git.LocalBranches(a.Root)
	if err != nil || slices.Contains(branches, name) {
		return err
	}
	for _, b := range branches {
		if strings.EqualFold(b, name) {
			return fmt.Errorf("branch %q already exists with different letter case", b)
		}
	}
	if git.RefExists(a.Root, "refs/remotes/"+name) {
		_, local, _ := strings.Cut(name, "/")
		return fmt.Errorf("%q is a remote branch: to branch off it, use `multitask new %s -b %s`", name, local, name)
	}
	return nil
}

// Create makes a worktree and its session. If any step fails, everything it made
// is removed again.
func (a *App) Create(opts CreateOpts) (_ Entry, err error) {
	if opts.Branch == "" {
		return Entry{}, errors.New("branch name required")
	}
	if err := a.CheckBranchName(opts.Branch); err != nil {
		return Entry{}, err
	}
	if opts.Base != "" && git.BranchExists(a.Root, opts.Branch) {
		return Entry{}, fmt.Errorf("branch %q already exists, so a base can't apply to it", opts.Branch)
	}
	path, err := a.newWorktreePath(opts.Branch)
	if err != nil {
		return Entry{}, err
	}
	e := Entry{Branch: opts.Branch, Path: path, HasWorktree: true}
	session, err := a.newSessionName(e)
	if err != nil {
		return Entry{}, err
	}
	if a.Tmux.HasSession(session) {
		return Entry{}, fmt.Errorf("tmux session %q already exists", session)
	}

	base := opts.Base
	if base == "" {
		base = a.Config.BaseBranch
	}
	isNew := !git.BranchExists(a.Root, opts.Branch)
	missing := missingDirs(filepath.Dir(path))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return Entry{}, err
	}
	// Creating the directory claims it, so a rollback only removes what is ours.
	if err := os.Mkdir(path, 0o755); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return Entry{}, fmt.Errorf("%s already exists", path)
		}
		return Entry{}, err
	}
	defer func() {
		if err == nil {
			return
		}
		if rerr := a.rollback(path, opts.Branch, isNew, missing); rerr != nil {
			err = fmt.Errorf("%w; cleaning up also failed: %v", err, rerr)
		}
	}()
	if err := git.AddWorktree(a.Root, path, opts.Branch, base); err != nil {
		return Entry{}, err
	}
	if isNew {
		if base == "" {
			base = git.CurrentBranch(a.Root)
		}
		if base != "" {
			_ = git.SetBranchBase(a.Root, opts.Branch, base)
		}
	}
	path = git.Canon(path)
	e.Path = path

	a.runSetup(path, opts.Branch, opts.Output)

	e.Session = session
	if err := a.StartSession(&e, opts.Agent); err != nil {
		return Entry{}, err
	}
	return e, nil
}

// rollback undoes a failed Create. The session needs no undoing here, as
// CreateSession leaves none behind.
func (a *App) rollback(path, branch string, newBranch bool, madeDirs []string) error {
	// This fails when git never got as far as registering the worktree.
	_ = git.RemoveWorktree(a.Root, path, true)
	errs := []error{os.RemoveAll(path)}
	if newBranch && git.BranchExists(a.Root, branch) {
		errs = append(errs, git.DeleteBranch(a.Root, branch, true))
	}
	for _, dir := range madeDirs {
		// Stops at the first directory something else has since used.
		if os.Remove(dir) != nil {
			break
		}
	}
	return errors.Join(errs...)
}

// missingDirs lists dir and its ancestors that don't exist yet, deepest first.
func missingDirs(dir string) []string {
	var missing []string
	for {
		if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
			return missing
		}
		missing = append(missing, dir)
		dir = filepath.Dir(dir)
	}
}

// runSetup failures are reported but not fatal: the worktree exists and the
// user can finish setup by hand in the shell pane.
func (a *App) runSetup(dir, branch string, out io.Writer) {
	if out == nil {
		out = io.Discard
	}
	for _, line := range a.Config.Setup {
		fmt.Fprintf(out, "setup: %s\n", line)
		cmd := exec.Command("sh", "-c", line)
		cmd.Dir = dir
		cmd.Stdout = out
		cmd.Stderr = out
		cmd.Env = append(os.Environ(),
			"MT_REPO_ROOT="+a.Root,
			"MT_WORKTREE="+dir,
			"MT_BRANCH="+branch,
		)
		if err := cmd.Run(); err != nil {
			fmt.Fprintf(out, "setup: %q failed: %v\n", line, err)
		}
	}
}

// StartSession creates the tmux session for an existing worktree.
func (a *App) StartSession(e *Entry, agent string) error {
	if !e.HasWorktree {
		return fmt.Errorf("worktree %s is missing", e.Path)
	}
	if agent == "" {
		agent = a.Config.DefaultAgent
	}
	agentCmd := a.Config.AgentCommand(agent)
	if agentCmd == "" {
		agent = ""
	} else {
		if commandMissing(a.Tmux.DefaultShell(), e.Path, agentCmd) {
			return fmt.Errorf("agent %q: command not found: %s", agent, agentCmd)
		}
		agentCmd = withHooks(agentCmd)
	}
	if e.Session == a.defaultSession(*e) {
		name, err := a.newSessionName(*e)
		if err != nil {
			return err
		}
		e.Session = name
	}
	err := a.Tmux.CreateSession(tmux.CreateSpec{
		Name:     e.Session,
		Dir:      e.Path,
		Repo:     a.Root,
		Branch:   e.Branch,
		Agent:    agent,
		AgentCmd: agentCmd,
	})
	if err != nil {
		return err
	}
	e.HasSession = true
	e.Agent = agent
	return nil
}

var (
	ErrKeepRootBranch = errors.New("won't delete the branch checked out in the source folder")
	ErrNoRootSession  = errors.New("the source folder has no session to stop")
)

// UnsafeError is a removal refused because only forcing it would go through.
type UnsafeError struct{ Reason string }

func (e *UnsafeError) Error() string { return e.Reason + " (use --force to discard)" }

// CheckRemove reports why e can't be removed with opts before anything is done.
func (a *App) CheckRemove(e Entry, opts RemoveOpts) error {
	switch {
	case e.IsRoot && opts.DeleteBranch:
		return ErrKeepRootBranch
	case e.IsRoot && !e.HasSession:
		return ErrNoRootSession
	case e.IsRoot || opts.Force:
		return nil
	}
	// Every loss is listed, as forcing accepts all of them at once.
	var losses []string
	if e.HasWorktree {
		dirty, err := git.IsDirty(e.Path)
		if err != nil {
			return err
		}
		if dirty {
			losses = append(losses, "uncommitted changes")
		}
		if git.CurrentBranch(e.Path) == "" && !git.HeadReferenced(e.Path) {
			losses = append(losses, "detached commits no branch or tag holds")
		}
	}
	if opts.DeleteBranch && git.BranchExists(a.Root, e.Branch) && !git.BranchMerged(a.Root, e.Branch) {
		losses = append(losses, fmt.Sprintf("branch %q isn't fully merged", e.Branch))
	}
	if losses != nil {
		return &UnsafeError{strings.Join(losses, ", ")}
	}
	return nil
}

type RemoveOpts struct {
	Force        bool
	DeleteBranch bool
}

// Remove tears down the worktree before the session, because the caller is
// often running inside the session being removed and would be killed with it.
func (a *App) Remove(e Entry, opts RemoveOpts) error {
	if err := a.CheckRemove(e, opts); err != nil {
		return err
	}
	if e.IsRoot {
		// The source folder and its branch are never removed, only the session.
		return a.Tmux.KillSession(e.Session)
	}
	if e.HasWorktree {
		if err := git.RemoveWorktree(a.Root, e.Path, opts.Force); err != nil {
			// git has refusals of its own, such as for submodules.
			if !opts.Force {
				return &UnsafeError{err.Error()}
			}
			return err
		}
	} else if err := git.Prune(a.Root); err != nil {
		return err
	}

	var branchErr error
	if opts.DeleteBranch && e.Branch != "" && e.Branch != "(detached)" {
		branchErr = git.DeleteBranch(a.Root, e.Branch, opts.Force)
	}

	if e.HasSession {
		if err := a.Tmux.KillSession(e.Session); err != nil {
			return err
		}
	}
	return branchErr
}
