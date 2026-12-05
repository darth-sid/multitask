package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/darth-sid/multitask/internal/tmux"
)

type State string

const (
	StateNone    State = ""
	StateWorking State = "working"
	// StateRunning means the agent is alive but its state is unknown: it has
	// no hooks (or none have fired yet) and silence detection is off.
	StateRunning State = "running"
	// StateNeedsInput means the agent is blocked mid-task on the user, e.g. a
	// permission prompt or a question. It is the most urgent state.
	StateNeedsInput State = "needs-input"
	// StateAsked means the agent finished its turn by asking the user a
	// question in prose. Hooks can't report this; it is inferred from the
	// final message, so it ranks between needs-input and done.
	StateAsked State = "asked"
	// StateDone means the agent finished its turn and is ready for the next prompt.
	StateDone State = "done"
	// StateMaybeWaiting is a guess from silence, for agents without hooks,
	// which can't tell needs-input and done apart.
	StateMaybeWaiting State = "maybe-waiting"
	// StateLegacyWaiting is reported by hooks from older multitask builds,
	// still loaded by agents started before needs-input and done existed.
	StateLegacyWaiting State = "waiting"
	// StateExited means the agent window is back at a shell prompt.
	StateExited State = "exited"
)

// ResolveState prefers what the agent's hooks reported. Otherwise, when quiet
// is non-negative, it falls back to output activity: an agent window silent
// for `quiet` is maybe waiting for input. The returned time is when that
// state began.
func ResolveState(s tmux.Session, now time.Time, quiet time.Duration) (State, time.Time) {
	if s.AgentPane == "" {
		return StateNone, time.Time{}
	}
	if s.AgentCommand != "" && strings.TrimPrefix(s.AgentCommand, "-") == s.Shell {
		return StateExited, time.Time{}
	}
	switch State(s.State) {
	case StateWorking, StateNeedsInput, StateAsked, StateDone:
		return State(s.State), s.StateAt
	case StateLegacyWaiting:
		return StateMaybeWaiting, s.StateAt
	}
	if quiet < 0 {
		return StateRunning, time.Time{}
	}
	if now.Sub(s.AgentActivity) >= quiet {
		return StateMaybeWaiting, s.AgentActivity
	}
	return StateWorking, s.AgentActivity
}

// withHooks adds state-reporting hooks to agents that support them. Claude
// Code takes them via --settings, which layers on top of the user's own
// settings, so neither ~/.claude nor the worktree is modified.
func withHooks(agentCmd string) string {
	fields := strings.Fields(agentCmd)
	if len(fields) == 0 || filepath.Base(fields[0]) != "claude" {
		return agentCmd
	}
	path, err := writeClaudeSettings()
	if err != nil {
		return agentCmd
	}
	return agentCmd + " --settings " + ShellQuote(path)
}

func writeClaudeSettings() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	hook := func(matcher string, state State) []map[string]any {
		entry := map[string]any{
			"hooks": []map[string]string{{"type": "command", "command": ShellQuote(exe) + " notify " + string(state)}},
		}
		if matcher != "" {
			entry["matcher"] = matcher
		}
		return []map[string]any{entry}
	}
	// Answering a prompt lets the tool run, and its PostToolUse flips the
	// state back to working.
	settings := map[string]any{
		"hooks": map[string]any{
			"UserPromptSubmit":  hook("", StateWorking),
			"PostToolUse":       hook("", StateWorking),
			"PermissionRequest": hook("", StateNeedsInput),
			"PreToolUse":        hook("AskUserQuestion|ExitPlanMode", StateNeedsInput),
			"Notification":      hook("elicitation_dialog", StateNeedsInput),
			"StopFailure":       hook("", StateNeedsInput),
			"Stop":              hook("", StateDone),
		},
	}
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return "", err
	}
	dir, err := stateDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "claude-settings.json")
	return path, os.WriteFile(path, data, 0o644)
}

func stateDir() (string, error) {
	if dir := os.Getenv("XDG_STATE_HOME"); dir != "" {
		return filepath.Join(dir, "multitask"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "multitask"), nil
}

func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// attentionStates lists the states that want the user, most urgent first,
// with the words used to describe them.
var attentionStates = []struct {
	state         State
	label, plural string
}{
	{StateNeedsInput, "needs input", "need input"},
	{StateAsked, "asked", "asked"},
	{StateDone, "done", "done"},
	{StateMaybeWaiting, "maybe waiting", "maybe waiting"},
}

// Rank orders states by urgency, lowest first.
func (s State) Rank() int {
	for i, a := range attentionStates {
		if a.state == s {
			return i
		}
	}
	if s == StateWorking || s == StateRunning {
		return len(attentionStates)
	}
	return len(attentionStates) + 1
}

func (s State) NeedsAttention() bool {
	return s.Rank() < len(attentionStates)
}

// StateLabel describes the agent for display, e.g. "needs input 3m".
func (e Entry) StateLabel(now time.Time) string {
	for _, a := range attentionStates {
		if a.state == e.State {
			return a.label + " " + Age(now.Sub(e.Since))
		}
	}
	return string(e.State)
}

// Summary counts states wanting attention, e.g. "1 needs input · 2 done", or "" for none.
func Summary(states []State) string {
	var parts []string
	for _, a := range attentionStates {
		n := 0
		for _, s := range states {
			if s == a.state {
				n++
			}
		}
		switch {
		case n == 1:
			parts = append(parts, "1 "+a.label)
		case n > 1:
			parts = append(parts, fmt.Sprintf("%d %s", n, a.plural))
		}
	}
	return strings.Join(parts, " · ")
}

func Age(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// EndsWithQuestion reports whether a message's last line is a question,
// ignoring trailing markdown such as **bold** or `code` markers.
func EndsWithQuestion(msg string) bool {
	lines := strings.Split(strings.TrimSpace(msg), "\n")
	last := strings.TrimRight(lines[len(lines)-1], " \t*_`)\"'")
	return strings.HasSuffix(last, "?")
}
