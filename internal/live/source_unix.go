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
// tmux against the given Claude Code configuration directory.
func NewDefaultSource(claudeDir string) Source {
	tmux := "tmux"
	for _, candidate := range tmuxCandidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			tmux = candidate
			break
		}
	}
	return NewScanner(ScannerConfig{ClaudeDir: claudeDir, Run: execRunner, TmuxBin: tmux})
}

func execRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}
