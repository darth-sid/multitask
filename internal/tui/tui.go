package tui

import (
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"multitask/internal/app"
	"multitask/internal/tmux"
)

const (
	listInterval    = 2 * time.Second
	previewInterval = 500 * time.Millisecond
)

func Run(a *app.App) error {
	_, err := tea.NewProgram(newModel(a)).Run()
	return err
}

type mode int

const (
	modeNormal mode = iota
	modeNew
	modeConfirmDelete
)

type model struct {
	app     *app.App
	entries []app.Entry
	cursor  int
	// selected tracks the highlighted worktree by path so the cursor survives
	// list refreshes that add, remove or reorder entries.
	selected string

	previewRole    string
	preview        string
	previewSession string

	mode   mode
	input  textinput.Model
	status string
	isErr  bool

	width, height int
}

type (
	entriesMsg struct {
		entries []app.Entry
		err     error
	}
	previewMsg struct {
		session, role, content string
	}
	listTickMsg    struct{}
	previewTickMsg struct{}
	doneMsg        struct {
		status string
		err    error
	}
	attachMsg struct{ session string }
)

func newModel(a *app.App) model {
	in := textinput.New()
	in.Prompt = "new: "
	in.Placeholder = "branch [agent]"
	return model{app: a, previewRole: "agent", input: in}
}

func (m model) Init() tea.Cmd {
	return tea.Batch(m.loadEntries(), m.capturePreview(), listTick(), previewTick())
}

func listTick() tea.Cmd {
	return tea.Tick(listInterval, func(time.Time) tea.Msg { return listTickMsg{} })
}

func previewTick() tea.Cmd {
	return tea.Tick(previewInterval, func(time.Time) tea.Msg { return previewTickMsg{} })
}

func (m model) loadEntries() tea.Cmd {
	return func() tea.Msg {
		entries, err := m.app.List()
		return entriesMsg{entries, err}
	}
}

func (m model) current() (app.Entry, bool) {
	if m.cursor < 0 || m.cursor >= len(m.entries) {
		return app.Entry{}, false
	}
	return m.entries[m.cursor], true
}

func (m model) capturePreview() tea.Cmd {
	e, ok := m.current()
	if !ok || !e.HasSession {
		return nil
	}
	role := m.previewRole
	return func() tea.Msg {
		content, err := m.app.Tmux.CaptureWindow(e.Session, role)
		if err != nil {
			content = err.Error()
		}
		return previewMsg{e.Session, role, content}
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
		m.entries = msg.entries
		m.cursor = 0
		for i, e := range m.entries {
			if e.Path == m.selected {
				m.cursor = i
			}
		}
		m.syncSelection()
		return m, nil

	case previewMsg:
		if e, ok := m.current(); ok && e.Session == msg.session && m.previewRole == msg.role {
			m.preview, m.previewSession = msg.content, msg.session
		}
		return m, nil

	case listTickMsg:
		return m, tea.Batch(m.loadEntries(), listTick())

	case previewTickMsg:
		return m, tea.Batch(m.capturePreview(), previewTick())

	case doneMsg:
		if msg.err != nil {
			m.setStatus(msg.err.Error(), true)
		} else {
			m.setStatus(msg.status, false)
		}
		return m, m.loadEntries()

	case attachMsg:
		if tmux.InsideTmux() {
			return m, func() tea.Msg {
				return doneMsg{err: m.app.Tmux.SwitchClient(msg.session)}
			}
		}
		return m, tea.ExecProcess(m.app.Tmux.AttachCommand(msg.session), func(err error) tea.Msg {
			return doneMsg{err: err}
		})

	case tea.KeyPressMsg:
		switch m.mode {
		case modeNew:
			return m.updateNew(msg)
		case modeConfirmDelete:
			return m.updateConfirmDelete(msg)
		}
		return m.updateNormal(msg)
	}
	return m, nil
}

func (m *model) setStatus(s string, isErr bool) {
	m.status, m.isErr = s, isErr
}

func (m *model) syncSelection() {
	if e, ok := m.current(); ok {
		m.selected = e.Path
	} else {
		m.selected = ""
	}
}

func (m *model) moveCursor(delta int) tea.Cmd {
	next := m.cursor + delta
	if next < 0 || next >= len(m.entries) {
		return nil
	}
	m.cursor = next
	m.syncSelection()
	m.preview = ""
	return m.capturePreview()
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
		if m.previewRole == "agent" {
			m.previewRole = "shell"
		} else {
			m.previewRole = "agent"
		}
		m.preview = ""
		return m, m.capturePreview()
	case "enter":
		e, ok := m.current()
		if !ok {
			return m, nil
		}
		return m, func() tea.Msg {
			if !e.HasSession {
				if err := m.app.StartSession(&e, ""); err != nil {
					return doneMsg{err: err}
				}
			}
			return attachMsg{e.Session}
		}
	case "n":
		m.mode = modeNew
		m.input.Reset()
		return m, m.input.Focus()
	case "d":
		if _, ok := m.current(); ok {
			m.mode = modeConfirmDelete
		}
		return m, nil
	}
	return m, nil
}

func (m model) updateNew(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = modeNormal
		m.input.Blur()
		return m, nil
	case "enter":
		fields := strings.Fields(m.input.Value())
		m.mode = modeNormal
		m.input.Blur()
		if len(fields) == 0 {
			return m, nil
		}
		opts := app.CreateOpts{Branch: fields[0]}
		if len(fields) > 1 {
			opts.Agent = strings.Join(fields[1:], " ")
		}
		m.setStatus("creating "+opts.Branch+"…", false)
		return m, func() tea.Msg {
			e, err := m.app.Create(opts)
			return doneMsg{status: "created " + e.Session, err: err}
		}
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

func (m model) updateConfirmDelete(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	m.mode = modeNormal
	e, ok := m.current()
	if !ok || msg.String() != "y" {
		return m, nil
	}
	m.setStatus("removing "+e.Branch+"…", false)
	return m, func() tea.Msg {
		err := m.app.Remove(e, app.RemoveOpts{})
		if err != nil {
			err = fmt.Errorf("%w; use `multitask rm -f %s` to force", err, e.Branch)
		}
		return doneMsg{status: "removed " + e.Branch, err: err}
	}
}

var (
	borderStyle   = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("8"))
	titleStyle    = lipgloss.NewStyle().Bold(true)
	dimStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	selectedStyle = lipgloss.NewStyle().Reverse(true)
	errStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	dirtyStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	statusStyles  = map[string]lipgloss.Style{
		"attached": lipgloss.NewStyle().Foreground(lipgloss.Color("4")),
		"running":  lipgloss.NewStyle().Foreground(lipgloss.Color("2")),
		"stopped":  dimStyle,
	}
	statusSymbols = map[string]string{"attached": "◉", "running": "●", "stopped": "○"}
)

func sessionStatus(e app.Entry) string {
	switch {
	case !e.HasSession:
		return "stopped"
	case e.Attached:
		return "attached"
	default:
		return "running"
	}
}

func (m model) View() tea.View {
	v := tea.NewView("")
	v.AltScreen = true
	v.WindowTitle = "multitask · " + m.app.Name
	if m.width == 0 || m.height < 6 {
		return v
	}

	// Two lines for header and footer, two for each box's top and bottom border.
	innerH := m.height - 4
	listW := m.listWidth()
	previewW := max(m.width-listW-4, 10)

	header := titleStyle.Render("multitask") + dimStyle.Render(" · "+m.app.Name)
	body := lipgloss.JoinHorizontal(lipgloss.Top,
		borderStyle.Render(m.renderList(listW, innerH)),
		borderStyle.Render(m.renderPreview(previewW, innerH)),
	)
	v.SetContent(header + "\n" + body + "\n" + ansi.Truncate(m.renderFooter(), m.width, "…"))
	return v
}

func (m model) listWidth() int {
	w := 24
	for _, e := range m.entries {
		w = max(w, len(e.Branch)+len(e.Agent)+6)
	}
	return min(w, m.width*2/5)
}

func (m model) renderList(w, h int) string {
	if len(m.entries) == 0 {
		return fitBlock([]string{dimStyle.Render("no worktrees"), dimStyle.Render("press n to create one")}, w, h)
	}
	start := max(0, m.cursor-h+1)
	var lines []string
	for i := start; i < len(m.entries) && len(lines) < h; i++ {
		e := m.entries[i]
		status := sessionStatus(e)
		dirty := " "
		if e.Dirty {
			dirty = "*"
		}
		name := ansi.Truncate(e.Branch, w-len(e.Agent)-5, "…")
		gap := max(w-4-lipgloss.Width(name)-len(e.Agent), 1)
		if i == m.cursor {
			row := fmt.Sprintf("%s %s%s%s%s", statusSymbols[status], name, dirty, strings.Repeat(" ", gap), e.Agent)
			lines = append(lines, selectedStyle.Render(ansi.Truncate(row, w, "")))
			continue
		}
		lines = append(lines, fmt.Sprintf("%s %s%s%s%s",
			statusStyles[status].Render(statusSymbols[status]), name, dirtyStyle.Render(dirty),
			strings.Repeat(" ", gap), dimStyle.Render(e.Agent)))
	}
	return fitBlock(lines, w, h)
}

func (m model) renderPreview(w, h int) string {
	e, ok := m.current()
	if !ok {
		return fitBlock(nil, w, h)
	}
	other := "shell"
	if m.previewRole == "shell" {
		other = "agent"
	}
	title := titleStyle.Render(e.Branch) + dimStyle.Render(fmt.Sprintf(" · %s  (tab: %s)", m.previewRole, other))
	lines := []string{title}

	switch {
	case !e.HasSession:
		lines = append(lines, "", dimStyle.Render("session stopped — enter to start it"))
	case m.previewSession == e.Session && m.preview != "":
		content := strings.Split(m.preview, "\n")
		for len(content) > 0 && strings.TrimSpace(ansi.Strip(content[len(content)-1])) == "" {
			content = content[:len(content)-1]
		}
		if extra := len(content) - (h - 1); extra > 0 {
			content = content[extra:]
		}
		lines = append(lines, content...)
	}
	return fitBlock(lines, w, h)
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
		e, _ := m.current()
		return fmt.Sprintf("remove %s (worktree and session, branch kept)? y/n", e.Branch)
	}
	if m.status != "" {
		if m.isErr {
			return errStyle.Render(m.status)
		}
		return m.status
	}
	return dimStyle.Render("enter attach · j/k move · tab agent/shell · n new · d delete · q quit")
}
