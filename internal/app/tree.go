package app

import (
	"slices"
	"sort"

	"github.com/darth-sid/multitask/internal/git"
)

// TreeRow is an entry placed in the branch tree.
type TreeRow struct {
	Entry
	// Parent is the ref the branch was cut from.
	Parent string
	// Prefix holds the tree-drawing characters, e.g. "│  └─ ".
	Prefix string
	// Group is set on the first row under each top-level parent, naming it.
	Group string
	// Ahead and Behind count commits relative to Parent, when HasCounts.
	Ahead, Behind int
	HasCounts     bool

	// Set only on rows from a Workspace. Heading names the repo on its first
	// row. A Placeholder stands in for a repo that couldn't be listed; Err
	// says why.
	Repo        *App
	Heading     string
	Placeholder bool
	Err         string
}

const (
	ungrouped = "(no branch)"
	detached  = "(detached)"
)

// Tree arranges entries under the branches they were cut from. Siblings keep
// the order of entries, so with List's ordering they stay sorted by urgency.
func (a *App) Tree(entries []Entry) []TreeRow {
	rows := make([]TreeRow, len(entries))
	for i, e := range entries {
		rows[i].Entry = e
	}
	a.resolveParents(rows)

	byBranch := map[string]int{}
	for i, r := range rows {
		if _, dup := byBranch[r.Branch]; !dup && r.Branch != detached {
			byBranch[r.Branch] = i
		}
	}
	parentIdx := make([]int, len(rows))
	for i, r := range rows {
		parentIdx[i] = -1
		if p, ok := byBranch[r.Parent]; ok && p != i {
			parentIdx[i] = p
		}
	}
	// Recorded bases are user-editable and could loop; cut any cycle found.
	for i := range rows {
		for p, steps := parentIdx[i], 0; p >= 0 && steps <= len(rows); p, steps = parentIdx[p], steps+1 {
			if p == i {
				parentIdx[i] = -1
				break
			}
		}
	}

	children := map[int][]int{}
	groupRoots := map[string][]int{}
	var groups []string
	for i, r := range rows {
		if p := parentIdx[i]; p >= 0 {
			children[p] = append(children[p], i)
			continue
		}
		// A branch with no parent, like main, needs no heading.
		g := r.Parent
		if g == "" && r.Branch == detached {
			g = ungrouped
		}
		if _, seen := groupRoots[g]; !seen {
			groups = append(groups, g)
		}
		groupRoots[g] = append(groupRoots[g], i)
	}

	out := make([]TreeRow, 0, len(rows))
	var walk func(i int, indent string, last bool)
	walk = func(i int, indent string, last bool) {
		branch, cont := "├─ ", "│  "
		if last {
			branch, cont = "└─ ", "   "
		}
		r := rows[i]
		r.Prefix = indent + branch
		out = append(out, r)
		kids := children[i]
		for k, c := range kids {
			walk(c, indent+cont, k == len(kids)-1)
		}
	}
	for _, g := range groups {
		roots := groupRoots[g]
		start := len(out)
		for k, r := range roots {
			walk(r, "", k == len(roots)-1)
		}
		out[start].Group = g
	}
	return out
}

// resolveParents fills in each row's parent and its distance from it.
func (a *App) resolveParents(rows []TreeRow) {
	f := a.newParentFinder(rows)
	for i := range rows {
		r := &rows[i]
		if r.Parent = f.parent(r.Branch); r.Parent == "" {
			continue
		}
		if ahead, behind, err := git.AheadBehind(a.Root, r.Branch, r.Parent); err == nil {
			r.Ahead, r.Behind, r.HasCounts = ahead, behind, true
		}
	}
}

// Parent returns the ref branch was cut from, as the tree shows it, or "" if
// it has none (e.g. a detached worktree). entries are the open worktrees.
func (a *App) Parent(entries []Entry, branch string) string {
	rows := make([]TreeRow, len(entries))
	for i, e := range entries {
		rows[i].Entry = e
	}
	return a.newParentFinder(rows).parent(branch)
}

type parentFinder struct {
	root       string
	tips       map[string]string
	recorded   map[string]string
	fallback   string
	candidates []string
	merged     map[string]map[string]bool
}

func (a *App) newParentFinder(rows []TreeRow) *parentFinder {
	f := &parentFinder{
		root:     a.Root,
		tips:     git.Tips(a.Root),
		recorded: git.BranchBases(a.Root),
		fallback: a.Config.BaseBranch,
		merged:   map[string]map[string]bool{},
	}
	if f.fallback == "" {
		if f.fallback = git.DefaultBranch(a.Root); f.fallback == "" {
			f.fallback = git.CurrentBranch(a.Root)
		}
	}

	// Candidates are tried in a fixed order so ties between branches at the
	// same commit resolve the same way every refresh, preferring the base.
	if _, ok := f.tips[f.fallback]; ok {
		f.candidates = append(f.candidates, f.fallback)
	}
	// The trunks are candidates even when no worktree has them checked out.
	for _, t := range git.Trunks {
		if _, ok := f.tips[t]; ok && t != f.fallback {
			f.candidates = append(f.candidates, t)
		}
	}
	var open []string
	for _, r := range rows {
		if _, ok := f.tips[r.Branch]; ok && !slices.Contains(f.candidates, r.Branch) {
			open = append(open, r.Branch)
		}
	}
	sort.Strings(open)
	f.candidates = append(f.candidates, open...)
	return f
}

func (f *parentFinder) mergedInto(ref string) map[string]bool {
	if m, ok := f.merged[ref]; ok {
		return m
	}
	m := map[string]bool{}
	for _, b := range git.MergedInto(f.root, ref) {
		m[b] = true
	}
	f.merged[ref] = m
	return m
}

// parent picks a base recorded at creation if it still resolves; otherwise
// the nearest open branch (or the base branch) whose tip is in the branch's
// history.
func (f *parentFinder) parent(branch string) string {
	tip, ok := f.tips[branch]
	if !ok || slices.Contains(git.Trunks, branch) {
		return ""
	}
	if base := f.recorded[branch]; base != "" && base != branch && git.RefExists(f.root, base) {
		return base
	}

	// A candidate at the branch's own tip can't be told apart from a
	// child, so only strict ancestors count.
	ancestors := f.mergedInto(branch)
	var found []string
	for _, c := range f.candidates {
		if c != branch && ancestors[c] && f.tips[c] != tip {
			found = append(found, c)
		}
	}
	for _, c := range found {
		nearest := true
		for _, d := range found {
			if f.tips[d] != f.tips[c] && f.mergedInto(d)[c] {
				nearest = false
				break
			}
		}
		if nearest {
			return c
		}
	}
	if branch == f.fallback {
		return ""
	}
	return f.fallback
}
