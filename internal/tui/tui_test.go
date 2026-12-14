package tui

import (
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/darth-sid/multitask/internal/app"
	"github.com/darth-sid/multitask/internal/config"
	"github.com/darth-sid/multitask/internal/tmux"
)

func key(t *testing.T, name string) tea.KeyPressMsg {
	t.Helper()
	k := map[string]tea.Key{
		"tab":    {Code: tea.KeyTab},
		"enter":  {Code: tea.KeyEnter},
		"ctrl+d": {Code: 'd', Mod: tea.ModCtrl},
		"ctrl+u": {Code: 'u', Mod: tea.ModCtrl},
	}[name]
	if k.Code == 0 {
		r := []rune(name)[0]
		k = tea.Key{Code: r, Text: name}
	}
	if got := tea.KeyPressMsg(k).String(); got != name {
		t.Fatalf("key %q builds as %q", name, got)
	}
	return tea.KeyPressMsg(k)
}

func press(t *testing.T, m model, names ...string) model {
	t.Helper()
	for _, n := range names {
		next, _ := m.Update(key(t, n))
		m = next.(model)
	}
	return m
}

// newTestModel has two worktrees without sessions, so no command it returns
// touches tmux.
func newTestModel() model {
	m := newModel(&app.Workspace{})
	m.width, m.height = 120, 20
	m.rows = []app.TreeRow{
		{Entry: app.Entry{Branch: "feat", Path: "/wt/feat", HasWorktree: true}},
		{Entry: app.Entry{Branch: "fix", Path: "/wt/fix", HasWorktree: true}},
	}
	m.syncSelection()
	return m
}

func diffLines(n int) []string {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = "+line"
	}
	return lines
}

func TestInitAsksForWindowSize(t *testing.T) {
	want := reflect.ValueOf(tea.RequestWindowSize).Pointer()
	for _, cmd := range newTestModel().Init()().(tea.BatchMsg) {
		if reflect.ValueOf(cmd).Pointer() == want {
			return
		}
	}
	t.Error("a resize during startup would be missed")
}

func TestTabCyclesPreviews(t *testing.T) {
	m := newTestModel()
	for _, want := range []string{"shell", "diff", "agent", "shell"} {
		m = press(t, m, "tab")
		if m.previewRole != want {
			t.Fatalf("previewRole = %q, want %q", m.previewRole, want)
		}
	}
}

func TestAttachOpensPreviewedWindow(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	const socket = "mt-test-attach"
	t.Setenv("MULTITASK_TMUX_SOCKET", socket)
	t.Cleanup(func() { exec.Command("tmux", "-L", socket, "kill-server").Run() })
	c := tmux.New()
	if err := c.CreateSession(tmux.CreateSpec{Name: "repo/feat", Dir: t.TempDir(), Agent: "a", AgentCmd: "true"}); err != nil {
		t.Fatal(err)
	}

	m := newTestModel()
	m.ws.Tmux = c
	m.rows[0].Session, m.rows[0].HasSession = "repo/feat", true
	for _, want := range []string{"shell", "agent"} {
		for m.previewRole != want {
			m = press(t, m, "tab")
		}
		_, cmd := m.Update(key(t, "enter"))
		if msg, ok := cmd().(attachMsg); !ok {
			t.Fatalf("enter on the %s tab: %#v", want, msg)
		}
		out, err := exec.Command("tmux", "-L", socket, "display-message", "-p", "-t", "=repo/feat:", "#{@mt_role}").Output()
		if got := strings.TrimSpace(string(out)); err != nil || got != want {
			t.Errorf("enter on the %s tab lands in %q, %v", want, got, err)
		}
	}
}

func TestJumpSelectsSessionRow(t *testing.T) {
	m := newTestModel()
	m.rows[1].Session, m.rows[1].HasSession = "repo/fix", true
	next, _ := m.Update(jumpMsg{"repo/fix"})
	if m = next.(model); m.selected != "/wt/fix" {
		t.Errorf("selected = %s, want the session's row", m.selected)
	}

	// A session the list doesn't have yet is selected by the next refresh.
	next, _ = m.Update(jumpMsg{"repo/new"})
	rows := append(m.rows, app.TreeRow{Entry: app.Entry{Branch: "new", Path: "/wt/new", Session: "repo/new", HasSession: true}})
	next, _ = next.(model).Update(entriesMsg{rows: rows})
	if m = next.(model); m.selected != "/wt/new" || m.jump != "" {
		t.Errorf("selected = %s, jump = %q; want the new row", m.selected, m.jump)
	}
}

func TestDiffScrollStaysInBounds(t *testing.T) {
	m := press(t, newTestModel(), "tab", "tab")
	next, _ := m.Update(diffMsg{path: "/wt/feat", lines: diffLines(100)})
	m = next.(model)
	page := m.diffPageHeight()
	maxScroll := 100 - page

	m = press(t, m, "K")
	if m.diffScroll != 0 {
		t.Errorf("scrolled above the top: %d", m.diffScroll)
	}
	m = press(t, m, "J", "J", "ctrl+d")
	if want := 2 + page/2; m.diffScroll != want {
		t.Errorf("after J J ctrl+d: scroll = %d, want %d", m.diffScroll, want)
	}
	for range 20 {
		m = press(t, m, "ctrl+d")
	}
	if m.diffScroll != maxScroll {
		t.Errorf("scroll = %d, want it held at the last page, %d", m.diffScroll, maxScroll)
	}

	// A refresh that shrinks the diff pulls the view back in range.
	next, _ = m.Update(diffMsg{path: "/wt/feat", lines: diffLines(10)})
	if m = next.(model); m.diffScroll != 0 {
		t.Errorf("after shrinking to one page: scroll = %d, want 0", m.diffScroll)
	}
}

func TestDiffResetsOnMoveAndScopeChange(t *testing.T) {
	m := press(t, newTestModel(), "tab", "tab")
	next, _ := m.Update(diffMsg{path: "/wt/feat", lines: diffLines(100)})
	m = press(t, next.(model), "J")

	m = press(t, m, "u")
	if !m.uncommitted || m.diffScroll != 0 || m.diff.lines != nil {
		t.Errorf("u: uncommitted=%v scroll=%d lines=%d; want a fresh uncommitted diff", m.uncommitted, m.diffScroll, len(m.diff.lines))
	}
	next, _ = m.Update(diffMsg{path: "/wt/feat", uncommitted: true, lines: diffLines(100)})
	m = press(t, next.(model), "J", "j")
	if m.selected != "/wt/fix" || m.diffScroll != 0 || m.diff.lines != nil {
		t.Errorf("j: selected=%s scroll=%d lines=%d; want fix with a fresh diff", m.selected, m.diffScroll, len(m.diff.lines))
	}
	if !m.uncommitted {
		t.Error("scope should carry over to the next worktree")
	}
}

func TestStaleDiffIgnored(t *testing.T) {
	m := press(t, newTestModel(), "tab", "tab")
	for _, msg := range []diffMsg{
		{path: "/wt/fix", lines: diffLines(3)},                     // another worktree
		{path: "/wt/feat", uncommitted: true, lines: diffLines(3)}, // the other scope
	} {
		next, _ := m.Update(msg)
		if got := next.(model); got.diff.lines != nil {
			t.Errorf("accepted stale diff %+v", msg)
		}
	}
}

func TestEnterInDiffOpensPager(t *testing.T) {
	m := press(t, newTestModel(), "tab", "tab")
	next, _ := m.Update(diffMsg{path: "/wt/feat"})
	next, cmd := next.(model).Update(key(t, "enter"))
	if m = next.(model); cmd != nil || m.status != "no changes" {
		t.Errorf("enter on an empty diff: cmd=%v status=%q; want no pager and a status", cmd != nil, m.status)
	}

	next, _ = m.Update(diffMsg{path: "/wt/feat", lines: diffLines(3)})
	if _, cmd = next.(model).Update(key(t, "enter")); cmd == nil {
		t.Error("enter on a diff with changes should open the pager")
	}
}

func TestRenderDiff(t *testing.T) {
	m := press(t, newTestModel(), "tab", "tab")
	e := m.rows[0].Entry
	cases := []struct {
		msg  diffMsg
		want string
	}{
		{diffMsg{path: "/wt/feat", parent: "main", lines: []string{"+added"}}, "diff   feat · vs main"},
		{diffMsg{path: "/wt/feat", parent: "main", lines: []string{"+added"}}, "+added"},
		{diffMsg{path: "/wt/feat", parent: "main"}, "no changes"},
		{diffMsg{path: "/wt/feat", err: errors.New("no parent branch to diff against")}, "no parent branch to diff against"},
	}
	for _, c := range cases {
		next, _ := m.Update(c.msg)
		if got := ansi.Strip(next.(model).renderDiff(e, 80, 10)); !strings.Contains(got, c.want) {
			t.Errorf("render of %+v lacks %q:\n%s", c.msg, c.want, got)
		}
	}
}

func TestSourceFolderRow(t *testing.T) {
	m := press(t, newTestModel(), "tab", "tab")
	m.rows[0].IsRoot = true
	e := m.rows[0].Entry
	if got := rowName(m.rows[0]); got != "⌂ feat" {
		t.Errorf("rowName = %q", got)
	}
	// A trunk has no parent to diff against, so the view falls back to uncommitted changes.
	if _, err := m.diffParent(m.rows[0], nil, true, false); err != nil {
		t.Errorf("source folder diff: %v", err)
	}
	if _, err := m.diffParent(m.rows[1], nil, true, false); err == nil {
		t.Error("a worktree with no parent should still be an error")
	}
	next, _ := m.Update(diffMsg{path: "/wt/feat", lines: []string{"+added"}})
	if got := ansi.Strip(next.(model).renderDiff(e, 80, 10)); !strings.Contains(got, "uncommitted · no parent branch") {
		t.Errorf("header lacks the no-parent note:\n%s", got)
	}
}

func TestFitBlock(t *testing.T) {
	lines := []string{
		"\x1b[31mred text that is far too long for the box\x1b[0m",
		"日本語の文字は二列ずつ",
		"short",
	}
	// An odd width makes a double-width character straddle the edge.
	out := strings.Split(fitBlock(lines, 11, 5), "\n")
	if len(out) != 5 {
		t.Fatalf("got %d lines, want 5", len(out))
	}
	for i, l := range out {
		if w := ansi.StringWidth(l); w != 11 {
			t.Errorf("line %d is %d cells wide, want 11: %q", i, w, l)
		}
	}
}

func TestRemovePrompts(t *testing.T) {
	m := press(t, newTestModel(), "D")
	if m.mode != modeConfirmDelete || !m.removal.opts.DeleteBranch {
		t.Fatalf("D: mode=%v opts=%+v", m.mode, m.removal.opts)
	}
	if got := ansi.Strip(m.renderFooter()); !strings.Contains(got, "session and branch") {
		t.Errorf("D prompt = %q", got)
	}
	if m = press(t, m, "n", "d"); m.removal.opts.DeleteBranch {
		t.Error("d should keep the branch")
	}

	refused := refusedMsg{removal: m.removal, reason: "uncommitted changes"}
	next, _ := press(t, m, "n").Update(refused)
	m = next.(model)
	// The cursor moving must not change what f removes.
	m.cursor = 1
	if got := ansi.Strip(m.renderFooter()); !strings.Contains(got, "force remove feat? f/n · uncommitted changes") {
		t.Errorf("force prompt = %q", got)
	}
	next, cmd := m.Update(key(t, "f"))
	if got := next.(model); cmd == nil || !got.removal.opts.Force || got.removal.entry.Branch != "feat" {
		t.Errorf("f: cmd=%v removal=%+v", cmd != nil, got.removal)
	}
	if _, cmd = m.Update(key(t, "y")); cmd != nil {
		t.Error("only f should force")
	}

	m = newTestModel()
	m.rows[0].IsRoot = true
	if m = press(t, m, "D"); m.mode != modeNormal || !m.isErr {
		t.Errorf("D on the source folder: mode=%v status=%q", m.mode, m.status)
	}
}

func TestNewRefusesBadInput(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	repo := &app.App{Root: root, Config: config.Default()}

	for _, input := range []string{"test branch", "fix claude now", "a..b"} {
		m := newTestModel()
		m.rows[0].Repo = repo
		m = press(t, m, "n")
		m.input.SetValue(input)
		next, cmd := m.Update(key(t, "enter"))
		if m = next.(model); cmd != nil || m.mode != modeNew || !m.isErr || m.input.Value() != input {
			t.Errorf("%q: cmd=%v mode=%v status=%q; want a refusal that keeps the input", input, cmd != nil, m.mode, m.status)
		}
	}
	for _, input := range []string{"feat", "feat codex", "feat none"} {
		if _, err := parseNew(repo, strings.Fields(input)); err != nil {
			t.Errorf("parseNew(%q) = %v", input, err)
		}
	}
}
