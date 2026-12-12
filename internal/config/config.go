package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

const RepoFileName = ".multitask.toml"

type Config struct {
	// WorktreeDir is a path template; {data}, {repo} and {branch} are
	// substituted. Relative paths resolve against the main repository root.
	WorktreeDir  string   `toml:"worktree_dir"`
	DefaultAgent string   `toml:"default_agent"`
	BaseBranch   string   `toml:"base_branch"`
	Setup        []string `toml:"setup"`
	// Repos are shown in the TUI even with no worktrees or sessions. Repos and
	// HomeKey are global config only.
	Repos []string `toml:"repos"`
	// HomeKey is bound in tmux's prefix table to jump to the home session;
	// "none" or "" leaves tmux's bindings alone.
	HomeKey string `toml:"home_key"`
	// QuietSeconds is how long an agent without hooks must produce no output
	// before it is considered maybe waiting for input. Negative disables it.
	QuietSeconds int `toml:"quiet_seconds"`
	// DetectQuestions marks a finished turn whose final message ends with a
	// question as "asked" rather than "done".
	DetectQuestions bool              `toml:"detect_questions"`
	Agents          map[string]string `toml:"agents"`
}

// AgentNone creates a shell-only session.
const AgentNone = "none"

func Default() Config {
	return Config{
		WorktreeDir:     "{data}/worktrees/{repo}.{branch}",
		DefaultAgent:    "claude",
		HomeKey:         "h",
		QuietSeconds:    -1,
		DetectQuestions: true,
		Agents: map[string]string{
			"claude": "claude",
			"codex":  "codex",
			"aider":  "aider",
			"gemini": "gemini",
		},
	}
}

// DataDir holds data worth keeping, such as worktrees. It honours
// XDG_DATA_HOME, falling back to ~/.local/share.
func DataDir() string {
	if dir := os.Getenv("XDG_DATA_HOME"); dir != "" {
		return filepath.Join(dir, "multitask")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "share", "multitask")
}

// GlobalPath honours XDG_CONFIG_HOME, falling back to ~/.config.
func GlobalPath() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "multitask", "config.toml")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "multitask", "config.toml")
}

// Load layers defaults, then the global config, then the repo's .multitask.toml.
// An empty repoRoot loads only the global config.
func Load(repoRoot string) (Config, error) {
	cfg := Default()
	if path := GlobalPath(); path != "" {
		if err := mergeFile(&cfg, path, false); err != nil {
			return cfg, err
		}
		for i, repo := range cfg.Repos {
			p, err := expandHome(repo)
			if err != nil {
				return cfg, err
			}
			if !filepath.IsAbs(p) {
				return cfg, fmt.Errorf("config %s: repos entry %q must be an absolute path or start with ~", path, repo)
			}
			cfg.Repos[i] = p
		}
	}
	if repoRoot == "" {
		return cfg, nil
	}
	return cfg, mergeFile(&cfg, filepath.Join(repoRoot, RepoFileName), true)
}

func expandHome(p string) (string, error) {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, p[1:]), nil
}

// globalOnly keys describe the whole tool rather than one repo.
var globalOnly = []string{"repos", "home_key"}

func mergeFile(cfg *Config, path string, repoLevel bool) error {
	var file Config
	md, err := toml.DecodeFile(path, &file)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("config %s: %w", path, err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		return fmt.Errorf("config %s: unknown key %q", path, undecoded[0].String())
	}

	if repoLevel {
		for _, key := range globalOnly {
			if md.IsDefined(key) {
				return fmt.Errorf("config %s: %q is only allowed in %s", path, key, GlobalPath())
			}
		}
	}

	if md.IsDefined("worktree_dir") {
		cfg.WorktreeDir = file.WorktreeDir
	}
	if md.IsDefined("default_agent") {
		cfg.DefaultAgent = file.DefaultAgent
	}
	if md.IsDefined("base_branch") {
		cfg.BaseBranch = file.BaseBranch
	}
	if md.IsDefined("detect_questions") {
		cfg.DetectQuestions = file.DetectQuestions
	}
	if md.IsDefined("quiet_seconds") {
		cfg.QuietSeconds = file.QuietSeconds
	}
	if md.IsDefined("home_key") {
		cfg.HomeKey = file.HomeKey
	}
	if md.IsDefined("repos") {
		cfg.Repos = file.Repos
	}
	if md.IsDefined("setup") {
		cfg.Setup = file.Setup
	}
	for name, cmd := range file.Agents {
		cfg.Agents[name] = cmd
	}
	return nil
}

// Quiet is negative when silence detection is disabled.
func (c Config) Quiet() time.Duration {
	if c.QuietSeconds < 0 {
		return -1
	}
	return time.Duration(c.QuietSeconds) * time.Second
}

// AgentCommand resolves an agent name to a command. Names not in the agents
// table are treated as literal commands so one-offs need no config.
func (c Config) AgentCommand(name string) string {
	if name == "" {
		name = c.DefaultAgent
	}
	if name == AgentNone || name == "" {
		return ""
	}
	if cmd, ok := c.Agents[name]; ok {
		return cmd
	}
	return name
}

func (c Config) WorktreePath(repoRoot, repoName, branch string) (string, error) {
	p := strings.NewReplacer("{data}", DataDir(), "{repo}", repoName, "{branch}", Slug(branch)).Replace(c.WorktreeDir)
	p, err := expandHome(p)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(repoRoot, p)
	}
	return filepath.Clean(p), nil
}

// Slug makes a name safe for directory names and tmux session names
// (tmux rejects '.' and ':'; '/' would nest directories).
func Slug(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	return b.String()
}
