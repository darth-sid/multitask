package app

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"

	"github.com/darth-sid/multitask/internal/config"
	"github.com/darth-sid/multitask/internal/git"
	"github.com/darth-sid/multitask/internal/tmux"
)

// HomeSession is the one tmux session that keeps the TUI running.
const HomeSession = "multitask"

// Workspace is every repository the TUI shows.
type Workspace struct {
	Tmux *tmux.Client
	// Start is the root of the repo the TUI was launched from.
	Start string
	// Home is set when the TUI is the one in the home session.
	Home bool

	listed []string

	// Rows are loaded off the UI goroutine, and refreshes can overlap.
	mu sync.Mutex
	// seen keeps a repo listed after its last worktree and session are gone.
	seen map[string]bool
	apps map[string]*App
}

// StartRoot is the repo containing dir. Outside a repo it falls back to that of
// a running session, and fails if there is none.
func StartRoot(t *tmux.Client, dir string) (string, error) {
	root, err := git.RepoRoot(dir)
	if err == nil {
		return root, nil
	}
	sessions, serr := t.ManagedSessions()
	if serr != nil {
		return "", serr
	}
	for _, s := range sessions {
		if root, rerr := git.RepoRoot(s.Repo); rerr == nil {
			return root, nil
		}
	}
	return "", fmt.Errorf("%w and no active session", err)
}

// NewWorkspace starts from StartRoot(dir).
func NewWorkspace(dir string) (*Workspace, error) {
	t := tmux.New()
	root, err := StartRoot(t, dir)
	if err != nil {
		return nil, err
	}
	cfg, err := config.Load("")
	if err != nil {
		return nil, err
	}
	a, err := Load(root)
	if err != nil {
		return nil, err
	}
	return &Workspace{
		Tmux: t, Start: root, listed: cfg.Repos,
		seen: map[string]bool{root: true}, apps: map[string]*App{root: a},
	}, nil
}

// roots finds repositories from running sessions, worktrees in the data
// directory, the global config, and those opened through `multitask`.
func (w *Workspace) roots(sessions []tmux.Session) []string {
	for _, s := range sessions {
		if s.Repo != "" {
			w.seen[git.Canon(s.Repo)] = true
		}
	}
	worktrees := filepath.Join(config.DataDir(), "worktrees")
	dirs, _ := os.ReadDir(worktrees)
	for _, d := range dirs {
		if root, err := git.RepoRoot(filepath.Join(worktrees, d.Name())); err == nil {
			w.seen[root] = true
		}
	}
	for _, root := range w.Tmux.HomeRepos(HomeSession) {
		w.seen[git.Canon(root)] = true
	}

	var roots []string
	for root := range w.seen {
		if _, err := os.Stat(root); err == nil {
			roots = append(roots, root)
		}
	}
	// A listed path that isn't a repo is kept so its error gets shown.
	for _, path := range w.listed {
		root, err := git.RepoRoot(path)
		if err != nil {
			root = git.Canon(path)
		}
		if !slices.Contains(roots, root) {
			roots = append(roots, root)
		}
	}
	return roots
}

func (w *Workspace) app(root string) (*App, error) {
	if a, ok := w.apps[root]; ok {
		return a, nil
	}
	a, err := Load(root)
	if err != nil {
		return nil, err
	}
	a.Tmux = w.Tmux
	w.apps[root] = a
	return a, nil
}

// Rows lists every repo's worktrees, grouped by repo. A repo that fails to
// load gets a placeholder row so it can still be selected.
func (w *Workspace) Rows(tree bool) ([]TreeRow, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	sessions, err := w.Tmux.ManagedSessions()
	if err != nil {
		return nil, err
	}
	roots := w.roots(sessions)
	labels := repoLabels(roots)
	sort.Slice(roots, func(i, j int) bool { return labels[roots[i]] < labels[roots[j]] })

	var rows []TreeRow
	for _, root := range roots {
		repoRows, a, err := w.repoRows(root, sessions, tree)
		if err != nil {
			a = &App{Root: root, Name: filepath.Base(root), Tmux: w.Tmux}
			repoRows = []TreeRow{{Entry: Entry{Path: root}, Placeholder: true, Err: err.Error()}}
		}
		for i := range repoRows {
			repoRows[i].Repo = a
		}
		repoRows[0].Heading = labels[root]
		rows = append(rows, repoRows...)
	}
	return rows, nil
}

func (w *Workspace) repoRows(root string, sessions []tmux.Session, tree bool) ([]TreeRow, *App, error) {
	a, err := w.app(root)
	if err != nil {
		return nil, nil, err
	}
	entries, err := a.entries(sessions)
	if err != nil {
		return nil, nil, err
	}
	if tree {
		return a.Tree(entries), a, nil
	}
	rows := make([]TreeRow, len(entries))
	for i, e := range entries {
		rows[i].Entry = e
	}
	return rows, a, nil
}

// repoLabels names each repo by its folder, adding the parent folder where
// that is ambiguous.
func repoLabels(roots []string) map[string]string {
	count := map[string]int{}
	for _, r := range roots {
		count[filepath.Base(r)]++
	}
	labels := map[string]string{}
	for _, r := range roots {
		labels[r] = filepath.Base(r)
		if count[labels[r]] > 1 {
			labels[r] = filepath.Join(filepath.Base(filepath.Dir(r)), labels[r])
		}
	}
	return labels
}
