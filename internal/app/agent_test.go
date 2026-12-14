package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCommandMissing(t *testing.T) {
	home := t.TempDir()
	rc := "myfunc() { :; }\nalias myalias=true\n"
	if err := os.WriteFile(filepath.Join(home, ".bashrc"), []byte(rc), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "local-agent"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	for cmd, want := range map[string]bool{
		"true --flag":     false,
		"FOO=1 true":      false,
		"myfunc":          false, // only the interactive shell knows these two
		"myalias -x":      false,
		"./local-agent":   false, // relative to the worktree
		`FOO="a b" true`:  false, // too complex to judge, so let through
		"mt-no-such-cmd":  true,
		"FOO=1 mt-nope":   true,
		"$HOME/mt-nope":   true,
		"./missing-agent": true,
	} {
		if got := commandMissing("bash", dir, cmd); got != want {
			t.Errorf("commandMissing(%q) = %v, want %v", cmd, got, want)
		}
	}
	// A shell that can't be run proves nothing about the command.
	if commandMissing("/no/such/shell", dir, "mt-no-such-cmd") {
		t.Error("an unusable shell should not refuse the agent")
	}
}
