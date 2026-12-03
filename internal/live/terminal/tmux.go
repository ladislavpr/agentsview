package terminal

import (
	"context"
	"os"
	"strconv"
	"strings"
)

// tmuxCandidates are checked before PATH: an app started from the Dock or a
// launch agent does not see the Homebrew directories on PATH. The live
// scanner looks in the same places.
var tmuxCandidates = []string{"/opt/homebrew/bin/tmux", "/usr/local/bin/tmux"}

func defaultTmuxBin() string {
	for _, candidate := range tmuxCandidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return "tmux"
}

var (
	tmuxPanesArgs   = []string{"list-panes", "-a", "-F", "#{pane_tty}\t#{pane_id}\t#{session_name}\t#{window_index}"}
	tmuxClientsArgs = []string{"list-clients", "-F", "#{client_tty}\t#{client_pid}\t#{client_session}"}
)

// tmuxTarget finds the pane whose tty is tty, and the client attached to
// its tmux session, if any. Panes are addressed by their ID (%N), which
// stays the same while panes around it close and renumber.
func (c *Controller) tmuxTarget(ctx context.Context, tty string) (*tmuxTarget, error) {
	out, err := c.output(ctx, commandTimeout, c.tmuxBin, tmuxPanesArgs...)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, ErrNoTerminal
	}
	var t *tmuxTarget
	for line := range strings.SplitSeq(string(out), "\n") {
		parts := strings.Split(strings.TrimSpace(line), "\t")
		if len(parts) < 4 || normalizeTTY(parts[0]) != tty || !strings.HasPrefix(parts[1], "%") {
			continue
		}
		window, err := strconv.Atoi(parts[3])
		if err != nil {
			continue
		}
		t = &tmuxTarget{paneID: parts[1], session: parts[2], window: window}
		break
	}
	if t == nil {
		return nil, ErrNoTerminal
	}
	// No client (a detached session) still lets text and keys reach the
	// pane; only focusing needs one.
	out, err = c.output(ctx, commandTimeout, c.tmuxBin, tmuxClientsArgs...)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return t, nil
	}
	for line := range strings.SplitSeq(string(out), "\n") {
		parts := strings.Split(strings.TrimSpace(line), "\t")
		if len(parts) < 3 || parts[2] != t.session {
			continue
		}
		t.clientTTY = normalizeTTY(parts[0])
		t.clientPID, _ = strconv.Atoi(parts[1])
		break
	}
	return t, nil
}

// selectTmuxPane shows the session's window and pane in its tmux client.
func (c *Controller) selectTmuxPane(ctx context.Context, t target) error {
	if t.tmux == nil {
		return nil
	}
	// "=" matches the session name exactly rather than as a prefix.
	window := "=" + t.tmux.session + ":" + strconv.Itoa(t.tmux.window)
	if err := c.command(ctx, c.tmuxBin, "select-window", "-t", window); err != nil {
		return err
	}
	return c.command(ctx, c.tmuxBin, "select-pane", "-t", t.tmux.paneID)
}
