package app

import (
	"os/exec"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/darth-sid/multitask/internal/tmux"
)

func TestResolveState(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	quiet := 5 * time.Second
	ago := func(d time.Duration) time.Time { return now.Add(-d) }

	tests := []struct {
		name      string
		session   tmux.Session
		want      State
		wantSince time.Time
	}{
		{"no agent", tmux.Session{}, StateNone, time.Time{}},
		{"agent exited to shell", tmux.Session{AgentPane: "%1", AgentCommand: "zsh", Shell: "zsh", State: "working"}, StateExited, time.Time{}},
		{"login shell", tmux.Session{AgentPane: "%1", AgentCommand: "-bash", Shell: "bash"}, StateExited, time.Time{}},
		{"agent run via a different shell", tmux.Session{AgentPane: "%1", AgentCommand: "sh", Shell: "zsh", AgentActivity: now}, StateWorking, now},
		{"hook says needs input despite output", tmux.Session{AgentPane: "%1", AgentCommand: "claude", State: "needs-input", StateAt: ago(time.Minute), AgentActivity: now}, StateNeedsInput, ago(time.Minute)},
		{"legacy hook says waiting", tmux.Session{AgentPane: "%1", AgentCommand: "claude", State: "waiting", StateAt: ago(time.Minute), AgentActivity: now}, StateMaybeWaiting, ago(time.Minute)},
		{"inferred question", tmux.Session{AgentPane: "%1", AgentCommand: "claude", State: "asked", StateAt: ago(time.Minute)}, StateAsked, ago(time.Minute)},
		{"hook says done", tmux.Session{AgentPane: "%1", AgentCommand: "claude", State: "done", StateAt: ago(time.Minute)}, StateDone, ago(time.Minute)},
		{"hook says working despite silence", tmux.Session{AgentPane: "%1", AgentCommand: "claude", State: "working", AgentActivity: ago(time.Hour)}, StateWorking, time.Time{}},
		{"no hooks, recent output", tmux.Session{AgentPane: "%1", AgentCommand: "aider", AgentActivity: ago(time.Second)}, StateWorking, ago(time.Second)},
		{"no hooks, quiet", tmux.Session{AgentPane: "%1", AgentCommand: "aider", AgentActivity: ago(time.Minute)}, StateMaybeWaiting, ago(time.Minute)},
	}
	for _, tt := range tests {
		got, since := ResolveState(tt.session, now, quiet)
		if got != tt.want || !since.Equal(tt.wantSince) {
			t.Errorf("%s: got (%q, %v), want (%q, %v)", tt.name, got, since, tt.want, tt.wantSince)
		}
	}
}

func TestResolveStateWithSilenceDetectionOff(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	tests := []struct {
		name    string
		session tmux.Session
		want    State
	}{
		{"no hooks, long silence", tmux.Session{AgentPane: "%1", AgentCommand: "aider", AgentActivity: now.Add(-time.Hour)}, StateRunning},
		{"hooks still win", tmux.Session{AgentPane: "%1", AgentCommand: "claude", State: "done"}, StateDone},
		{"exited still detected", tmux.Session{AgentPane: "%1", AgentCommand: "zsh", Shell: "zsh"}, StateExited},
	}
	for _, tt := range tests {
		if got, _ := ResolveState(tt.session, now, -1); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestLessOrdersByUrgencyThenLongestWaiting(t *testing.T) {
	now := time.Now()
	entries := []*Entry{
		{Branch: "a-idle"},
		{Branch: "b-working", State: StateWorking},
		{Branch: "c-done-new", State: StateDone, Since: now.Add(-time.Second)},
		{Branch: "d-done-old", State: StateDone, Since: now.Add(-time.Hour)},
		{Branch: "e-maybe-old", State: StateMaybeWaiting, Since: now.Add(-2 * time.Hour)},
		{Branch: "f-input-new", State: StateNeedsInput, Since: now},
		{Branch: "g-asked", State: StateAsked, Since: now},
	}
	sort.Slice(entries, func(i, j int) bool { return less(entries[i], entries[j]) })
	var got []string
	for _, e := range entries {
		got = append(got, e.Branch)
	}
	want := "f-input-new g-asked d-done-old c-done-new e-maybe-old b-working a-idle"
	if strings.Join(got, " ") != want {
		t.Errorf("got %v, want %s", got, want)
	}
}

func TestWithHooksOnlyWrapsClaude(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if got := withHooks("aider --model x"); got != "aider --model x" {
		t.Errorf("non-claude agent changed: %q", got)
	}
	got := withHooks("claude --model opus")
	if !strings.HasPrefix(got, "claude --model opus --settings '") || !strings.HasSuffix(got, "claude-settings.json'") {
		t.Errorf("claude not wrapped: %q", got)
	}
}

func TestSummary(t *testing.T) {
	got := Summary([]State{StateDone, StateWorking, StateNeedsInput, StateDone, StateMaybeWaiting, StateNone})
	if want := "1 needs input · 2 done · 1 maybe waiting"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := Summary([]State{StateWorking}); got != "" {
		t.Errorf("got %q, want empty", got)
	}
}

func TestEndsWithQuestion(t *testing.T) {
	cases := map[string]bool{
		"Done. Want me to also update the tests?":          true,
		"Updated 3 files.\n\n**Should I push this?**\n":    true,
		"Which approach do you prefer: `a` or `b`?":        true,
		"Is this right? I went ahead and fixed it anyway.": false,
		"All done!": false,
		"":          false,
	}
	for msg, want := range cases {
		if got := EndsWithQuestion(msg); got != want {
			t.Errorf("EndsWithQuestion(%q) = %v, want %v", msg, got, want)
		}
	}
}

// ShellQuote output is run by sh (agent commands, the home_key binding), so
// check it survives a round trip.
func TestShellQuote(t *testing.T) {
	for _, s := range []string{"", "plain", "with space", "it's", `"double" $HOME \back`, "new\nline", "''"} {
		out, err := exec.Command("sh", "-c", "printf %s "+ShellQuote(s)).Output()
		if err != nil {
			t.Fatalf("%q: %v", s, err)
		}
		if string(out) != s {
			t.Errorf("round trip of %q gave %q", s, out)
		}
	}
}

func TestAge(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0:                          "0s",
		59 * time.Second:           "59s",
		time.Minute:                "1m",
		time.Hour - time.Second:    "59m",
		time.Hour:                  "1h",
		24*time.Hour - time.Second: "23h",
		24 * time.Hour:             "1d",
		50 * time.Hour:             "2d",
	} {
		if got := Age(d); got != want {
			t.Errorf("Age(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestStateLabel(t *testing.T) {
	now := time.Now()
	since := now.Add(-3 * time.Minute)
	for state, want := range map[State]string{
		StateNeedsInput: "needs input 3m",
		StateWorking:    string(StateWorking),
	} {
		if got := (Entry{State: state, Since: since}).StateLabel(now); got != want {
			t.Errorf("StateLabel(%s) = %q, want %q", state, got, want)
		}
	}
}
