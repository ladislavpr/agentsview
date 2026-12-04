//go:build !windows

package live

import (
	"context"
	"os"
	"os/exec"
)

// tmuxCandidates are checked before PATH: an app started from the Dock or a
// launch agent does not see the Homebrew directories on PATH.
var tmuxCandidates = []string{"/opt/homebrew/bin/tmux", "/usr/local/bin/tmux"}

// NewDefaultSource returns a Scanner that runs the system's ps, lsof and
// tmux against the given Claude Code configuration directory. builtin, when
// not nil, names the sessions shown in built-in terminals; own, when not
// nil, lists the server's own claude processes, which are left out.
func NewDefaultSource(claudeDir string, builtin BuiltinTerminals, own OwnProcesses) Source {
	tmux := "tmux"
	for _, candidate := range tmuxCandidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			tmux = candidate
			break
		}
	}
	return NewScanner(ScannerConfig{ClaudeDir: claudeDir, Run: execRunner, TmuxBin: tmux, Builtin: builtin, Own: own})
}

func execRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}
