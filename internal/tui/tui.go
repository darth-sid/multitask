package tui

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/darth-sid/multitask/internal/app"
	"github.com/darth-sid/multitask/internal/config"
	"github.com/darth-sid/multitask/internal/tmux"
)

const (
	listInterval    = 2 * time.Second
	previewInterval = 500 * time.Millisecond
)

func Run(ws *app.Workspace) error {
	m := newModel(ws)
	m.selectedRepo = ws.Start
	final, err := tea.NewProgram(m).Run()
	if err != nil {
		return err
	}
	if m, ok := final.(model); ok && m.reexec {
		return syscall.Exec(m.exe, []string{m.exe, "--inline"}, os.Environ())
	}
	return nil
}

// binaryUpdated reports whether the executable was rebuilt or upgraded since
// startup. A long-running TUI would otherwise keep running, and creating
// sessions with, old code. The settle delay avoids exec'ing a half-written file.
func (m model) binaryUpdated() bool {
	if m.exe == "" {
		return false
	}
	info, err := os.Stat(m.exe)
	if err != nil {
		return false
	}
	mod := info.ModTime()
	return mod.After(m.exeModTime) && time.Since(mod) > time.Second
}

type mode int

const (
	modeNormal mode = iota
	modeNew
	modeConfirmDelete
	modeConfirmForce
)

// removal is held from the prompt on, as a refresh can move the cursor.
type removal struct {
	repo  *app.App
	entry app.Entry
	opts  app.RemoveOpts
}

type model struct {
	ws *app.Workspace
	// rows are the entries in display order; in list view they carry no tree data.
	rows   []app.TreeRow
	tree   bool
	cursor int
	// selected tracks the highlighted worktree by path so the cursor survives
	// list refreshes that add, remove or reorder entries.
	selected string
	// selectedRepo is where the cursor goes when selected disappears.
	selectedRepo string
	// jump is a session to select once a refresh has listed it.
	jump string

	// previewRole is "agent", "shell" or "diff".
	previewRole    string
	preview        string
	previewSession string

	// The diff preview: against the parent branch, or only uncommitted changes.
	uncommitted bool
	diff        diffMsg
	diffScroll  int

	mode mode
	// newRepo is where modeNew creates the worktree.
	newRepo *app.App
	// newBase is the branch to cut from in modeNew; "" uses the configured default.
	newBase string
	input   textinput.Model
	// removal is what modeConfirmDelete and modeConfirmForce ask about.
	removal removal
	// refusal is why modeConfirmForce is asking.
	refusal string
	status  string
	isErr   bool

	width, height int

	exe        string
	exeModTime time.Time
	reexec     bool
}

type (
	entriesMsg struct {
		rows []app.TreeRow
		err  error
	}
	previewMsg struct {
		session, role, content string
	}
	diffMsg struct {
		path        string
		uncommitted bool
		parent      string
		lines       []string
		err         error
	}
	listTickMsg    struct{}
	previewTickMsg struct{}
	doneMsg        struct {
		status string
		err    error
	}
	refusedMsg struct {
		removal removal
		reason  string
	}
	attachMsg struct{ session string }
	jumpMsg   struct{ session string }
	pagerMsg  struct {
		cmd     *exec.Cmd
		cleanup func()
	}
)

func newModel(ws *app.Workspace) model {
	in := textinput.New()
	in.Prompt = "new: "
	in.Placeholder = "branch [agent]"
	m := model{ws: ws, previewRole: "agent", input: in}
	if exe, err := os.Executable(); err == nil {
		if info, err := os.Stat(exe); err == nil {
			m.exe, m.exeModTime = exe, info.ModTime()
		}
	}
	return m
}

func (m model) Init() tea.Cmd {
	// Bubble Tea misses a resize that lands during startup, as when tmux switches a
	// client to a just-created session, so ask again once it is listening.
	return tea.Batch(tea.RequestWindowSize, m.loadEntries(), m.capturePreview(), listTick(), previewTick())
}

func listTick() tea.Cmd {
	return tea.Tick(listInterval, func(time.Time) tea.Msg { return listTickMsg{} })
}

func previewTick() tea.Cmd {
	return tea.Tick(previewInterval, func(time.Time) tea.Msg { return previewTickMsg{} })
}

func (m model) loadEntries() tea.Cmd {
	tree := m.tree
	return func() tea.Msg {
		rows, err := m.ws.Rows(tree)
		return entriesMsg{rows: rows, err: err}
	}
}

// takeJump picks up the session the user came to the home session from.
func (m model) takeJump() tea.Cmd {
	// Moving the cursor under a prompt would change what it acts on.
	if !m.ws.Home || m.mode != modeNormal {
		return nil
	}
	return func() tea.Msg {
		if session := m.ws.Tmux.TakeSessionOption(app.HomeSession, tmux.OptJump); session != "" {
			return jumpMsg{session}
		}
		return nil
	}
}

func (m *model) jumpTo(session string) (tea.Cmd, bool) {
	for i, r := range m.rows {
		if r.HasSession && r.Session == session {
			return m.moveCursor(i - m.cursor), true
		}
	}
	return nil, false
}

// current is the selected worktree; a repo placeholder row is not one.
func (m model) current() (app.Entry, bool) {
	row, ok := m.currentRow()
	if !ok || row.Placeholder {
		return app.Entry{}, false
	}
	return row.Entry, true
}

func (m model) currentRow() (app.TreeRow, bool) {
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		return app.TreeRow{}, false
	}
	return m.rows[m.cursor], true
}

// repoEntries are the worktrees sharing row's repo.
func (m model) repoEntries(row app.TreeRow) []app.Entry {
	var entries []app.Entry
	for _, r := range m.rows {
		if r.Repo == row.Repo && !r.Placeholder {
			entries = append(entries, r.Entry)
		}
	}
	return entries
}

func (m model) multiRepo() bool {
	return len(m.rows) > 0 && m.rows[0].Repo != m.rows[len(m.rows)-1].Repo
}

func (m model) capturePreview() tea.Cmd {
	e, ok := m.current()
	if m.previewRole == "diff" && ok {
		return m.loadDiff()
	}
	if !ok || !e.HasSession {
		return nil
	}
	role := m.previewRole
	return func() tea.Msg {
		content, err := m.ws.Tmux.CaptureWindow(e.Session, role)
		if err != nil {
			content = err.Error()
		}
		return previewMsg{e.Session, role, content}
	}
}

// maxDiffLines caps what the preview holds; `multitask diff` shows the rest.
const maxDiffLines = 20000

func (m model) loadDiff() tea.Cmd {
	row := m.rows[m.cursor]
	entries := m.repoEntries(row)
	uncommitted, tree, width := m.uncommitted, m.tree, m.previewWidth()
	return func() tea.Msg {
		msg := diffMsg{path: row.Path, uncommitted: uncommitted}
		parent, err := m.diffParent(row, entries, tree, uncommitted)
		if err != nil {
			msg.err = err
			return msg
		}
		msg.parent = parent
		text, err := row.Repo.DiffText(row.Entry, parent, width)
		if err != nil {
			msg.err = err
			return msg
		}
		lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
		if text == "" {
			lines = nil
		}
		if extra := len(lines) - maxDiffLines; extra > 0 {
			lines = append(lines[:maxDiffLines], dimStyle.Render(fmt.Sprintf("… %d more lines: multitask diff %s", extra, row.Branch)))
		}
		for i, l := range lines {
			// Tabs would throw off width measurement and box alignment.
			lines[i] = strings.ReplaceAll(l, "\t", "    ")
		}
		msg.lines = lines
		return msg
	}
}

// diffParent is the ref a diff compares against: "" for uncommitted changes.
func (m model) diffParent(row app.TreeRow, entries []app.Entry, tree, uncommitted bool) (string, error) {
	if uncommitted {
		return "", nil
	}
	parent := row.Parent
	if !tree {
		parent = row.Repo.Parent(entries, row.Branch)
	}
	if parent == "" && !row.IsRoot {
		return "", fmt.Errorf("no parent branch to diff against")
	}
	return parent, nil
}

// openPager shows the selected diff full screen in git's pager.
func (m model) openPager() tea.Cmd {
	row := m.rows[m.cursor]
	entries := m.repoEntries(row)
	tree, uncommitted := m.tree, m.uncommitted
	return func() tea.Msg {
		parent, err := m.diffParent(row, entries, tree, uncommitted)
		if err != nil {
			return doneMsg{err: err}
		}
		cmd, cleanup, err := row.Repo.DiffCommand(row.Entry, parent)
		if err != nil {
			cleanup()
			return doneMsg{err: err}
		}
		// git's default LESS=FRX quits at once on a diff that fits the screen,
		// which would flash straight back to the TUI.
		if _, set := os.LookupEnv("LESS"); !set {
			if cmd.Env == nil {
				cmd.Env = os.Environ()
			}
			cmd.Env = append(cmd.Env, "LESS=RX")
		}
		return pagerMsg{cmd, cleanup}
	}
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.input.SetWidth(min(40, max(msg.Width-40, 10)))
		return m, nil

	case entriesMsg:
		if msg.err != nil {
			m.setStatus(msg.err.Error(), true)
			return m, nil
		}
		m.rows = msg.rows
		m.restoreCursor()
		var cmd tea.Cmd
		if m.jump != "" {
			// A session that still isn't listed isn't one of ours.
			cmd, _ = m.jumpTo(m.jump)
			m.jump = ""
		}
		return m, cmd

	case previewMsg:
		if e, ok := m.current(); ok && e.Session == msg.session && m.previewRole == msg.role {
			m.preview, m.previewSession = msg.content, msg.session
		}
		return m, nil

	case diffMsg:
		if e, ok := m.current(); ok && m.previewRole == "diff" && e.Path == msg.path && m.uncommitted == msg.uncommitted {
			m.diff = msg
			m.scrollDiff(0)
		}
		return m, nil

	case listTickMsg:
		if m.mode == modeNormal && m.binaryUpdated() {
			m.reexec = true
			return m, tea.Quit
		}
		cmds := []tea.Cmd{m.loadEntries(), listTick()}
		// Diffs are costlier than a pane capture, so they refresh at the list's pace.
		if m.previewRole == "diff" {
			cmds = append(cmds, m.capturePreview())
		}
		return m, tea.Batch(cmds...)

	case previewTickMsg:
		if m.previewRole == "diff" {
			return m, tea.Batch(m.takeJump(), previewTick())
		}
		return m, tea.Batch(m.takeJump(), m.capturePreview(), previewTick())

	case jumpMsg:
		if cmd, ok := m.jumpTo(msg.session); ok {
			return m, cmd
		}
		m.jump = msg.session
		return m, m.loadEntries()

	case doneMsg:
		if msg.err != nil {
			m.setStatus(msg.err.Error(), true)
		} else {
			m.setStatus(msg.status, false)
		}
		return m, m.loadEntries()

	case refusedMsg:
		// Don't take the keyboard from a prompt opened in the meantime.
		if m.mode != modeNormal {
			m.setStatus(msg.reason, true)
			return m, nil
		}
		m.mode, m.removal, m.refusal = modeConfirmForce, msg.removal, msg.reason
		m.setStatus("", false)
		return m, nil

	case attachMsg:
		if tmux.InsideTmux() {
			return m, func() tea.Msg {
				return doneMsg{err: m.ws.Tmux.SwitchClient(msg.session)}
			}
		}
		return m, tea.ExecProcess(m.ws.Tmux.AttachCommand(msg.session), func(err error) tea.Msg {
			return doneMsg{err: err}
		})

	case pagerMsg:
		return m, tea.ExecProcess(msg.cmd, func(err error) tea.Msg {
			msg.cleanup()
			return doneMsg{err: err}
		})

	case tea.KeyPressMsg:
		switch m.mode {
		case modeNew:
			return m.updateNew(msg)
		case modeConfirmDelete:
			return m.updateConfirmDelete(msg)
		case modeConfirmForce:
			return m.updateConfirmForce(msg)
		}
		return m.updateNormal(msg)
	}
	return m, nil
}

func (m *model) setStatus(s string, isErr bool) {
	m.status, m.isErr = s, isErr
}

func (m *model) syncSelection() {
	m.selected = ""
	if row, ok := m.currentRow(); ok {
		m.selected = row.Path
		m.selectedRepo = ""
		if row.Repo != nil {
			m.selectedRepo = row.Repo.Root
		}
	}
}

// restoreCursor finds the selected row after a refresh, falling back to the
// first row of its repo.
func (m *model) restoreCursor() {
	m.cursor = 0
	for i := len(m.rows) - 1; i >= 0; i-- {
		if r := m.rows[i]; r.Repo != nil && r.Repo.Root == m.selectedRepo {
			m.cursor = i
		}
	}
	for i, r := range m.rows {
		if r.Path == m.selected {
			m.cursor = i
		}
	}
	m.syncSelection()
}

func (m *model) moveCursor(delta int) tea.Cmd {
	next := m.cursor + delta
	if next < 0 || next >= len(m.rows) {
		return nil
	}
	m.cursor = next
	m.syncSelection()
	m.preview = ""
	m.resetDiff()
	return m.capturePreview()
}

func (m *model) resetDiff() {
	m.diff, m.diffScroll = diffMsg{}, 0
}

// scrollDiff moves the diff view by delta lines, keeping its last page in view.
func (m *model) scrollDiff(delta int) {
	maxScroll := max(len(m.diff.lines)-m.diffPageHeight(), 0)
	m.diffScroll = min(max(m.diffScroll+delta, 0), maxScroll)
}

// diffPageHeight is the diff lines visible below the preview's header.
func (m model) diffPageHeight() int {
	return max(m.height-4-previewHeaderLines, 1)
}

func (m model) updateNormal(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	m.status = ""
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "j", "down":
		return m, m.moveCursor(1)
	case "k", "up":
		return m, m.moveCursor(-1)
	case "tab":
		m.previewRole = map[string]string{"agent": "shell", "shell": "diff", "diff": "agent"}[m.previewRole]
		m.preview = ""
		m.resetDiff()
		return m, m.capturePreview()
	case "u":
		if m.previewRole == "diff" {
			m.uncommitted = !m.uncommitted
			m.resetDiff()
			return m, m.capturePreview()
		}
	case "J", "K", "ctrl+d", "ctrl+u", "pgdown", "pgup":
		if m.previewRole == "diff" {
			page := m.diffPageHeight()
			m.scrollDiff(map[string]int{"J": 1, "K": -1, "ctrl+d": page / 2, "ctrl+u": -page / 2, "pgdown": page, "pgup": -page}[msg.String()])
		}
	case "t":
		m.tree = !m.tree
		return m, m.loadEntries()
	case "enter", "a":
		e, ok := m.current()
		if !ok {
			return m, nil
		}
		repo := m.rows[m.cursor].Repo
		if msg.String() == "enter" && m.previewRole == "diff" {
			if m.diff.path == e.Path && m.diff.err == nil && len(m.diff.lines) == 0 {
				m.setStatus("no changes", false)
				return m, nil
			}
			return m, m.openPager()
		}
		role := m.previewRole
		return m, func() tea.Msg {
			if !e.HasSession {
				if err := repo.StartSession(&e, ""); err != nil {
					return doneMsg{err: err}
				}
			}
			if role != "diff" {
				// A shell-only session has no agent window; attach to what it has.
				_ = m.ws.Tmux.SelectWindow(e.Session, role)
			}
			return attachMsg{e.Session}
		}
	case "n":
		return m, m.startNew("")
	case "b":
		e, ok := m.current()
		if !ok || !e.HasWorktree || e.Branch == "(detached)" {
			m.setStatus("select a worktree on a branch to branch off it", true)
			return m, nil
		}
		return m, m.startNew(e.Branch)
	case "d", "D":
		e, ok := m.current()
		if !ok {
			return m, nil
		}
		opts := app.RemoveOpts{DeleteBranch: msg.String() == "D"}
		switch {
		case e.IsRoot && opts.DeleteBranch:
			m.setStatus(app.ErrKeepRootBranch.Error(), true)
		case e.IsRoot && !e.HasSession:
			m.setStatus("the source folder has no session to stop", true)
		default:
			m.mode, m.removal = modeConfirmDelete, removal{m.rows[m.cursor].Repo, e, opts}
		}
		return m, nil
	}
	return m, nil
}

func (m *model) startNew(base string) tea.Cmd {
	row, ok := m.currentRow()
	if !ok {
		return nil
	}
	if row.Err != "" {
		m.setStatus(row.Err, true)
		return nil
	}
	m.mode, m.newRepo, m.newBase = modeNew, row.Repo, base
	prompt := "new"
	if m.multiRepo() {
		prompt += " in " + row.Repo.Name
	}
	if base != "" {
		prompt += " off " + base
	}
	m.input.Prompt = prompt + ": "
	m.input.Reset()
	return m.input.Focus()
}

// parseNew reads "branch [agent]". Only configured agents are accepted, so a
// space typed into a branch name isn't mistaken for a command to run.
func parseNew(repo *app.App, fields []string) (app.CreateOpts, error) {
	opts := app.CreateOpts{Branch: fields[0]}
	if len(fields) > 1 {
		opts.Agent = fields[1]
		_, known := repo.Config.Agents[opts.Agent]
		if len(fields) > 2 || !known && opts.Agent != config.AgentNone {
			agents := append(slices.Sorted(maps.Keys(repo.Config.Agents)), config.AgentNone)
			return opts, fmt.Errorf("no spaces in branch names (try %q); after a space comes an agent: %s",
				strings.Join(fields, "-"), strings.Join(agents, ", "))
		}
	}
	return opts, repo.CheckBranchName(opts.Branch)
}

func (m model) updateNew(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	m.status = ""
	switch msg.String() {
	case "esc":
		m.mode = modeNormal
		m.input.Blur()
		return m, nil
	case "enter":
		fields := strings.Fields(m.input.Value())
		if len(fields) == 0 {
			m.mode = modeNormal
			m.input.Blur()
			return m, nil
		}
		opts, err := parseNew(m.newRepo, fields)
		if err != nil {
			m.setStatus(err.Error(), true)
			return m, nil
		}
		opts.Base = m.newBase
		m.mode = modeNormal
		m.input.Blur()
		m.setStatus("creating "+opts.Branch+"…", false)
		repo := m.newRepo
		return m, func() tea.Msg {
			e, err := repo.Create(opts)
			return doneMsg{status: "created " + e.Session, err: err}
		}
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

func (m model) updateConfirmDelete(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	m.mode = modeNormal
	if msg.String() != "y" {
		return m, nil
	}
	m.setStatus("removing "+m.removal.entry.Branch+"…", false)
	return m, m.removal.run()
}

func (m model) updateConfirmForce(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	m.mode = modeNormal
	if msg.String() != "f" {
		return m, nil
	}
	m.removal.opts.Force = true
	m.setStatus("removing "+m.removal.entry.Branch+"…", false)
	return m, m.removal.run()
}

func (r removal) run() tea.Cmd {
	return func() tea.Msg {
		err := r.repo.Remove(r.entry, r.opts)
		var unsafe *app.UnsafeError
		if errors.As(err, &unsafe) {
			return refusedMsg{r, unsafe.Reason}
		}
		return doneMsg{status: "removed " + r.entry.Branch, err: err}
	}
}

var (
	borderStyle   = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("8"))
	titleStyle    = lipgloss.NewStyle().Bold(true)
	dimStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	selectedStyle = lipgloss.NewStyle().Reverse(true)
	errStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	dirtyStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	urgentStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("1")).Bold(true)
	askedStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("208")).Bold(true)
	doneStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	maybeStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	indicators    = map[string]struct {
		symbol string
		style  lipgloss.Style
	}{
		"needs-input":   {"●", urgentStyle},
		"asked":         {"?", askedStyle},
		"done":          {"✓", doneStyle},
		"maybe-waiting": {"◌", maybeStyle},
		"working":       {"◐", lipgloss.NewStyle().Foreground(lipgloss.Color("4"))},
		"running":       {"◐", dimStyle},
		"exited":        {"○", dimStyle},
		"shell":         {"·", dimStyle},
		"stopped":       {"○", dimStyle},
	}
)

// kind summarises an entry for the list: the agent's state when it has one,
// otherwise whether the session is a plain shell or not running at all.
func kind(e app.Entry) string {
	switch {
	case !e.HasSession:
		return "stopped"
	case e.State != app.StateNone:
		return string(e.State)
	default:
		return "shell"
	}
}

func label(e app.Entry, now time.Time) string {
	if l := e.StateLabel(now); l != "" {
		return l
	}
	return kind(e)
}

// stateStyles colours state labels; the header takes the most urgent one present.
var stateStyles = map[app.State]lipgloss.Style{
	app.StateNeedsInput:   urgentStyle,
	app.StateAsked:        askedStyle,
	app.StateDone:         doneStyle,
	app.StateMaybeWaiting: maybeStyle,
}

func (m model) summary() string {
	states := make([]app.State, len(m.rows))
	mostUrgent := app.StateNone
	for i, e := range m.rows {
		states[i] = e.State
		if e.State.Rank() < mostUrgent.Rank() {
			mostUrgent = e.State
		}
	}
	if s := app.Summary(states); s != "" {
		return "  " + stateStyles[mostUrgent].Render(s)
	}
	return ""
}

func (m model) View() tea.View {
	v := tea.NewView("")
	v.AltScreen = true
	v.WindowTitle = "multitask"
	if m.width == 0 || m.height < 6 {
		return v
	}

	// Two lines for header and footer, two for each box's top and bottom border.
	innerH := m.height - 4
	listW := m.listWidth()
	previewW := m.previewWidth()

	header := titleStyle.Render("multitask") + m.summary()
	// The footer is taken up by the input, so a refused name is explained here.
	if m.mode == modeNew && m.isErr && m.status != "" {
		header = errStyle.Render(m.status)
	}
	body := lipgloss.JoinHorizontal(lipgloss.Top,
		borderStyle.Render(m.renderList(listW, innerH)),
		borderStyle.Render(m.renderPreview(previewW, innerH)),
	)
	v.SetContent(ansi.Truncate(header, m.width, "…") + "\n" + body + "\n" + ansi.Truncate(m.renderFooter(), m.width, "…"))
	return v
}

func (m model) previewWidth() int {
	return max(m.width-m.listWidth()-4, 10)
}

func (m model) listWidth() int {
	w := 28
	now := time.Now()
	for _, r := range m.rows {
		w = max(w, len(r.Heading)+2)
		if !r.Placeholder {
			w = max(w, ansi.StringWidth(r.Prefix)+len(rowName(r))+len(label(r.Entry, now))+len(counts(r))+7)
		}
		if r.Group != "" {
			w = max(w, len(r.Group)+2)
		}
	}
	return min(w, m.width*2/5)
}

func (m model) renderList(w, h int) string {
	if len(m.rows) == 0 {
		return fitBlock(nil, w, h)
	}
	now := time.Now()
	var lines []string
	cursorLine := 0
	for i, r := range m.rows {
		if r.Heading != "" {
			if i > 0 {
				lines = append(lines, "")
			}
			lines = append(lines, titleStyle.Render(ansi.Truncate(r.Heading, w, "…")))
		}
		if r.Group != "" {
			lines = append(lines, dimStyle.Render(ansi.Truncate(r.Group, w, "…")))
		}
		if i == m.cursor {
			cursorLine = len(lines)
		}
		lines = append(lines, m.renderRow(r, i == m.cursor, w, now))
	}
	start := max(0, cursorLine-h+1)
	return fitBlock(lines[start:], w, h)
}

// rowName marks the source folder, whose branch can change under it.
func rowName(r app.TreeRow) string {
	if r.IsRoot {
		return "⌂ " + r.Branch
	}
	return r.Branch
}

func (m model) renderRow(r app.TreeRow, selected bool, w int, now time.Time) string {
	if r.Placeholder {
		text, style := "  can't load", errStyle
		if selected {
			style = selectedStyle
		}
		return style.Render(ansi.Truncate(text, w, "…"))
	}
	ind := indicators[kind(r.Entry)]
	lbl := label(r.Entry, now)
	dirty := " "
	if r.Dirty {
		dirty = "*"
	}
	cnt := counts(r)
	right := lbl
	if cnt != "" {
		right = cnt + "  " + lbl
	}
	prefixW := ansi.StringWidth(r.Prefix)
	name := ansi.Truncate(rowName(r), w-prefixW-len(right)-5, "…")
	gap := strings.Repeat(" ", max(w-prefixW-4-lipgloss.Width(name)-ansi.StringWidth(right), 1))
	prefix := dimStyle.Render(r.Prefix)
	if selected {
		row := ind.symbol + " " + name + dirty + gap + right
		return prefix + selectedStyle.Render(ansi.Truncate(row, w-prefixW, ""))
	}
	lblStyle, ok := stateStyles[r.State]
	if !ok {
		lblStyle = dimStyle
	}
	styledCnt := ""
	if cnt != "" {
		styledCnt = countsStyled(r) + "  "
	}
	return prefix + ind.style.Render(ind.symbol) + " " + name + dirtyStyle.Render(dirty) + gap + styledCnt + lblStyle.Render(lbl)
}

// counts shows commits ahead of and behind the parent branch, e.g. "↑3 ↓1",
// leaving out zeros. Being behind means the parent moved on: time to rebase.
func counts(r app.TreeRow) string {
	var parts []string
	if r.HasCounts && r.Ahead > 0 {
		parts = append(parts, fmt.Sprintf("↑%d", r.Ahead))
	}
	if r.HasCounts && r.Behind > 0 {
		parts = append(parts, fmt.Sprintf("↓%d", r.Behind))
	}
	return strings.Join(parts, " ")
}

func countsStyled(r app.TreeRow) string {
	var parts []string
	if r.Ahead > 0 {
		parts = append(parts, dimStyle.Render(fmt.Sprintf("↑%d", r.Ahead)))
	}
	if r.Behind > 0 {
		parts = append(parts, dirtyStyle.Render(fmt.Sprintf("↓%d", r.Behind)))
	}
	return strings.Join(parts, " ")
}

func (m model) renderPreview(w, h int) string {
	e, ok := m.current()
	if !ok {
		row, ok := m.currentRow()
		if !ok {
			return fitBlock(nil, w, h)
		}
		lines := []string{titleStyle.Render(row.Repo.Name) + dimStyle.Render(" · "+row.Repo.Root), "", errStyle.Render(row.Err)}
		return fitBlock(lines, w, h)
	}
	if m.previewRole == "diff" {
		return m.renderDiff(e, w, h)
	}
	detail := ""
	if m.previewRole == "agent" {
		detail = e.Agent
	}
	lines := m.previewHeader(e, detail, "", w)

	switch {
	case !e.HasSession:
		lines = append(lines, "", dimStyle.Render("session stopped — enter to start it"))
	case m.previewSession == e.Session && m.preview != "":
		content := strings.Split(m.preview, "\n")
		for len(content) > 0 && strings.TrimSpace(ansi.Strip(content[len(content)-1])) == "" {
			content = content[:len(content)-1]
		}
		if extra := len(content) - (h - previewHeaderLines); extra > 0 {
			content = content[extra:]
		}
		lines = append(lines, content...)
	}
	return fitBlock(lines, w, h)
}

func (m model) renderDiff(e app.Entry, w, h int) string {
	loaded := m.diff.path == e.Path && m.diff.uncommitted == m.uncommitted
	detail := "vs parent"
	switch {
	case m.uncommitted:
		detail = "uncommitted"
	case m.diff.parent != "":
		detail = "vs " + m.diff.parent
	case loaded && m.diff.err == nil:
		detail = "uncommitted · no parent branch"
	}
	position := ""
	if loaded && len(m.diff.lines) > 0 {
		last := min(m.diffScroll+m.diffPageHeight(), len(m.diff.lines))
		position = fmt.Sprintf("%d–%d of %d", m.diffScroll+1, last, len(m.diff.lines))
	}
	lines := m.previewHeader(e, detail, position, w)
	switch {
	case !loaded:
	case m.diff.err != nil:
		lines = append(lines, "", errStyle.Render(m.diff.err.Error()))
	case len(m.diff.lines) == 0:
		lines = append(lines, "", dimStyle.Render("no changes"))
	default:
		lines = append(lines, m.diff.lines[min(m.diffScroll, len(m.diff.lines)):]...)
	}
	return fitBlock(lines, w, h)
}

const previewHeaderLines = 2

var (
	previewTabs  = []string{"agent", "shell", "diff"}
	previewColor = map[string]string{"agent": "4", "shell": "2", "diff": "5"}
)

// previewHeader is the preview's tab strip, with the active view highlighted
// in its own colour, then the branch and detail, then a rule.
func (m model) previewHeader(e app.Entry, detail, right string, w int) []string {
	var tabs []string
	for _, t := range previewTabs {
		if t == m.previewRole {
			style := lipgloss.NewStyle().Bold(true).Reverse(true).Foreground(lipgloss.Color(previewColor[t]))
			tabs = append(tabs, style.Render(" "+t+" "))
		} else {
			tabs = append(tabs, dimStyle.Render(" "+t+" "))
		}
	}
	left := strings.Join(tabs, "") + "  " + titleStyle.Render(e.Branch)
	if e.IsRoot {
		left += dimStyle.Render(" ⌂")
	}
	if detail != "" {
		left += dimStyle.Render(" · " + detail)
	}
	if right != "" {
		if gap := w - lipgloss.Width(left) - lipgloss.Width(right); gap >= 2 {
			left += strings.Repeat(" ", gap) + dimStyle.Render(right)
		}
	}
	return []string{left, dimStyle.Render(strings.Repeat("─", w))}
}

// fitBlock forces lines into exactly w×h cells so the boxes never jitter. The
// trailing reset stops colours in captured pane output bleeding past a line.
func fitBlock(lines []string, w, h int) string {
	out := make([]string, h)
	for i := range out {
		var line string
		if i < len(lines) {
			line = ansi.Truncate(lines[i], w, "")
		}
		out[i] = line + "\x1b[0m" + strings.Repeat(" ", max(w-ansi.StringWidth(line), 0))
	}
	return strings.Join(out, "\n")
}

func (m model) renderFooter() string {
	switch m.mode {
	case modeNew:
		return m.input.View() + dimStyle.Render("  enter create · esc cancel")
	case modeConfirmDelete:
		e := m.removal.entry
		if e.IsRoot {
			return fmt.Sprintf("stop the session of the source folder (folder and %s kept)? y/n", e.Branch)
		}
		if m.removal.opts.DeleteBranch && e.Branch != "(detached)" {
			return fmt.Sprintf("remove %s (worktree, session and branch)? y/n", e.Branch)
		}
		return fmt.Sprintf("remove %s (worktree and session, branch kept)? y/n", e.Branch)
	case modeConfirmForce:
		// The keys come first: a long reason is cut off at the right edge.
		return errStyle.Render(fmt.Sprintf("force remove %s? f/n · %s", m.removal.entry.Branch, m.refusal))
	}
	if m.status != "" {
		if m.isErr {
			return errStyle.Render(m.status)
		}
		return m.status
	}
	if m.previewRole == "diff" {
		return dimStyle.Render("enter open in pager · a attach · j/k move · J/K ctrl+d/u scroll · u uncommitted/vs parent · tab agent · t tree/list · q quit")
	}
	return dimStyle.Render("enter attach · j/k move · tab agent/shell/diff · t tree/list · n new · b branch off · d delete · D delete+branch · q quit")
}
