package app

import (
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
}

const ungrouped = "(no branch)"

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
		if _, dup := byBranch[r.Branch]; !dup && r.Parent != "" {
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
		g := r.Parent
		if g == "" {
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

// resolveParents fills in each row's parent and its distance from it. A base
// recorded at creation wins; otherwise the parent is inferred as the nearest
// open branch (or the base branch) whose tip is in the branch's history.
func (a *App) resolveParents(rows []TreeRow) {
	tips := git.Tips(a.Root)
	recorded := git.BranchBases(a.Root)
	fallback := a.Config.BaseBranch
	if fallback == "" {
		fallback = git.CurrentBranch(a.Root)
	}

	// Candidates are tried in a fixed order so ties between branches at the
	// same commit resolve the same way every refresh, preferring the base.
	var candidates []string
	if _, ok := tips[fallback]; ok {
		candidates = append(candidates, fallback)
	}
	var open []string
	for _, r := range rows {
		if _, ok := tips[r.Branch]; ok && r.Branch != fallback {
			open = append(open, r.Branch)
		}
	}
	sort.Strings(open)
	candidates = append(candidates, open...)

	merged := map[string]map[string]bool{}
	mergedInto := func(ref string) map[string]bool {
		if m, ok := merged[ref]; ok {
			return m
		}
		m := map[string]bool{}
		for _, b := range git.MergedInto(a.Root, ref) {
			m[b] = true
		}
		merged[ref] = m
		return m
	}

	for i := range rows {
		r := &rows[i]
		tip, ok := tips[r.Branch]
		if !ok {
			continue
		}
		if base := recorded[r.Branch]; base != "" {
			if ahead, behind, err := git.AheadBehind(a.Root, r.Branch, base); err == nil {
				r.Parent, r.Ahead, r.Behind, r.HasCounts = base, ahead, behind, true
				continue
			}
		}

		// A candidate at the branch's own tip can't be told apart from a
		// child, so only strict ancestors count.
		ancestors := mergedInto(r.Branch)
		var found []string
		for _, c := range candidates {
			if c != r.Branch && ancestors[c] && tips[c] != tip {
				found = append(found, c)
			}
		}
		r.Parent = fallback
		for _, c := range found {
			nearest := true
			for _, d := range found {
				if tips[d] != tips[c] && mergedInto(d)[c] {
					nearest = false
					break
				}
			}
			if nearest {
				r.Parent = c
				break
			}
		}
		if r.Parent == "" {
			continue
		}
		if ahead, behind, err := git.AheadBehind(a.Root, r.Branch, r.Parent); err == nil {
			r.Ahead, r.Behind, r.HasCounts = ahead, behind, true
		}
	}
}
