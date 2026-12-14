package app

import (
	"context"
	"errors"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"
)

var (
	assignment = regexp.MustCompile(`^[A-Za-z_]\w*=`)
	// plainWord is a command name or path the shell can look up unquoted.
	plainWord = regexp.MustCompile(`^[\w~$./{}+][\w~$./{}+-]*$`)
)

// commandMissing reports whether shell has nothing to run for command. It asks
// an interactive shell, which knows the aliases and functions that the agent
// window will. Anything it can't judge is let through.
func commandMissing(shell, dir, command string) bool {
	fields := strings.Fields(command)
	for len(fields) > 0 && assignment.MatchString(fields[0]) {
		fields = fields[1:]
	}
	if len(fields) == 0 || !plainWord.MatchString(fields[0]) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, shell, "-i", "-c", "type "+fields[0]+" >/dev/null 2>&1 || exit 127")
	cmd.Dir = dir
	// Without its own session an interactive shell can take over the terminal.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	var exit *exec.ExitError
	return errors.As(cmd.Run(), &exit) && exit.ExitCode() == 127
}
