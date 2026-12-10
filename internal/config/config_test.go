package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestWorktreePath(t *testing.T) {
	home, _ := os.UserHomeDir()
	t.Setenv("XDG_DATA_HOME", "/xdg")
	tests := []struct {
		tmpl, want string
	}{
		{Default().WorktreeDir, "/xdg/multitask/worktrees/app.feat-login"},
		{"../{repo}.worktrees/{branch}", "/src/app.worktrees/feat-login"},
		{"~/.multitask/{repo}/{branch}", filepath.Join(home, ".multitask/app/feat-login")},
		{"/abs/{branch}", "/abs/feat-login"},
	}
	for _, tt := range tests {
		cfg := Config{WorktreeDir: tt.tmpl}
		got, err := cfg.WorktreePath("/src/app", "app", "feat/login")
		if err != nil {
			t.Fatal(err)
		}
		if got != tt.want {
			t.Errorf("%s: got %s, want %s", tt.tmpl, got, tt.want)
		}
	}
}

func TestSlug(t *testing.T) {
	if got := Slug("feat/v1.2:x"); got != "feat-v1-2-x" {
		t.Errorf("got %q", got)
	}
}

func TestAgentCommand(t *testing.T) {
	cfg := Default()
	cases := map[string]string{
		"":                "claude",
		"codex":           "codex",
		AgentNone:         "",
		"my-agent --fast": "my-agent --fast",
	}
	for in, want := range cases {
		if got := cfg.AgentCommand(in); got != want {
			t.Errorf("AgentCommand(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLoadLayering(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	os.MkdirAll(filepath.Join(xdg, "multitask"), 0o755)
	os.WriteFile(filepath.Join(xdg, "multitask", "config.toml"), []byte(`
default_agent = "codex"
worktree_dir = "~/wt/{repo}/{branch}"
[agents]
claude = "claude --verbose"
`), 0o644)

	repo := t.TempDir()
	os.WriteFile(filepath.Join(repo, RepoFileName), []byte(`
worktree_dir = "../wt/{branch}"
setup = ["npm ci"]
`), 0o644)

	cfg, err := Load(repo)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DefaultAgent != "codex" {
		t.Errorf("default_agent = %q", cfg.DefaultAgent)
	}
	if cfg.WorktreeDir != "../wt/{branch}" {
		t.Errorf("repo config should override global, got %q", cfg.WorktreeDir)
	}
	if cfg.Agents["claude"] != "claude --verbose" || cfg.Agents["aider"] != "aider" {
		t.Errorf("agents not merged: %v", cfg.Agents)
	}
	if len(cfg.Setup) != 1 {
		t.Errorf("setup = %v", cfg.Setup)
	}
}

func TestLoadRejectsUnknownKeys(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	repo := t.TempDir()
	os.WriteFile(filepath.Join(repo, RepoFileName), []byte(`worktree_drr = "x"`), 0o644)
	if _, err := Load(repo); err == nil {
		t.Fatal("expected error for typo'd key")
	}
}

func TestReposIsGlobalOnly(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	if err := os.MkdirAll(filepath.Dir(GlobalPath()), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{
		GlobalPath():                      `repos = ["~/code/a", "/b"]`,
		filepath.Join(repo, RepoFileName): `repos = ["/c"]`,
	} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := Load(repo)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{filepath.Join(home, "code/a"), "/b"}; !slices.Equal(cfg.Repos, want) {
		t.Errorf("Repos = %q, want %q", cfg.Repos, want)
	}
}
