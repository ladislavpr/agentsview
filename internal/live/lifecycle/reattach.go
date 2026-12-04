package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"os"

	"go.kenn.io/agentsview/internal/live"
)

var (
	// ErrNotDetached reports a session that is not in a tmux session
	// without a client: there is nothing to reattach.
	ErrNotDetached = errors.New("the session is not in a detached tmux session")
	// ErrInvalidTmuxName reports a tmux session name with control or
	// invisible formatting characters.
	ErrInvalidTmuxName = errors.New("the tmux session name holds control characters")
)

// Reattach opens a new tab, in the built-in terminal or the terminal app,
// that attaches to the detached tmux session a session runs in. app names
// the terminal app when terminal is TerminalApp.
func (s *Service) Reattach(ctx context.Context, id, terminal, app string) (Launched, error) {
	if !validTerminal(terminal, app) {
		return Launched{}, ErrInvalidTerminal
	}
	if s.launcher == nil {
		return Launched{}, ErrNoLauncher
	}
	sess, err := s.lookup(ctx, id)
	if err != nil {
		return Launched{}, err
	}
	plan, err := s.reattachPlan(sess, terminal)
	if err != nil {
		return Launched{}, err
	}
	plan.App = app
	launched, err := s.launcher.Launch(ctx, plan)
	if err != nil {
		return Launched{}, fmt.Errorf("lifecycle: open terminal: %w", err)
	}
	return launched, nil
}

// reattachPlan builds `tmux attach-session -t =<name>` for a session in a
// tmux session no client shows. The name comes from tmux through the live
// snapshot; it is passed as one argument, never parsed by a shell
// unquoted.
func (s *Service) reattachPlan(sess live.Session, terminal string) (LaunchPlan, error) {
	if sess.Status == live.StatusFinished {
		return LaunchPlan{}, ErrEnded
	}
	if sess.Terminal.Tmux == nil || !sess.Orphaned {
		return LaunchPlan{}, ErrNotDetached
	}
	name := sess.Terminal.Tmux.Session
	if name == "" || !plainPath("/"+name) {
		return LaunchPlan{}, ErrInvalidTmuxName
	}
	cwd := sess.Cwd
	if info, err := os.Stat(cwd); err != nil || !info.IsDir() || !plainPath(cwd) {
		cwd = s.home
	}
	return LaunchPlan{
		Terminal: terminal,
		Cwd:      cwd,
		// "=" matches the session name exactly, not as a prefix.
		Argv:  []string{s.tmuxBin, "attach-session", "-t", "=" + name},
		Title: name,
	}, nil
}
