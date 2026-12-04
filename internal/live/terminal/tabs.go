package terminal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"

	"go.kenn.io/agentsview/internal/live/pty"
	"go.kenn.io/agentsview/internal/shellquote"
)

// AppTmux opens a new session as a detached tmux session rather than in a
// terminal app's tab; the user attaches to it when they want.
const AppTmux = "tmux"

// ErrInvalidCommand reports a folder or command word holding control
// characters, which would act on the shell's line editor while the command
// is typed into a tab.
var ErrInvalidCommand = errors.New("the folder or command holds control characters")

// tmuxStartTimeout bounds starting a detached tmux session, which runs the
// user's login shell first.
const tmuxStartTimeout = 15 * time.Second

// tabOpener is an adapter that can open a new tab running a command.
type tabOpener interface {
	openTab(ctx context.Context, c *Controller, command string) error
}

// tabCloser is an adapter that can close the tab on a tty. closeTab
// reports whether it found and closed one.
type tabCloser interface {
	closeTab(ctx context.Context, c *Controller, tty string) (bool, error)
}

// TabRequest is a new tab to open: a terminal app's tab, or a detached tmux
// session (AppTmux). The server builds every part of it.
type TabRequest struct {
	// App is iterm, terminal-app or AppTmux.
	App string
	// Cwd is the folder the command starts in.
	Cwd string
	// Argv is the program and its arguments. For AppTmux it must be a
	// `tmux new-session` command, which is started detached.
	Argv []string
}

// OpenTab opens a tab in a terminal app whose shell changes to req.Cwd and
// runs req.Argv, quoted word by word. For AppTmux it starts the tmux
// session req.Argv describes detached instead, through the user's login
// shell so that claude finds the PATH the user's terminals have. iTerm2
// and Terminal open tabs on macOS only; other apps report ErrUnsupported.
// Opening a tab moves windows, so it waits its turn with the other
// operations.
func (c *Controller) OpenTab(ctx context.Context, req TabRequest) error {
	if len(req.Argv) == 0 || hasControl(req.Cwd) || slices.ContainsFunc(req.Argv, hasControl) {
		return ErrInvalidCommand
	}
	if req.App == AppTmux {
		return c.startDetachedTmux(ctx, req)
	}
	command := "cd " + shellquote.POSIX(req.Cwd) + " && " + shellWords(req.Argv)
	opener, err := c.tabOpenerFor(req.App)
	if err != nil {
		return err
	}
	return c.oneAtATime(ctx, func() error { return opener.openTab(ctx, c, command) })
}

// CanOpenTab reports, without opening anything, whether OpenTab can open a
// tab in app on this platform: nil for AppTmux and the terminal apps that
// open tabs here, else ErrUnsupported.
func (c *Controller) CanOpenTab(app string) error {
	if app == AppTmux {
		return nil
	}
	_, err := c.tabOpenerFor(app)
	return err
}

// tabOpenerFor returns the adapter that opens tabs in app, or
// ErrUnsupported.
func (c *Controller) tabOpenerFor(app string) (tabOpener, error) {
	a, err := c.adapterFor(app)
	if err != nil {
		if errors.Is(err, ErrNoTerminal) {
			return nil, ErrUnsupported
		}
		return nil, err
	}
	opener, ok := a.(tabOpener)
	if !ok {
		return nil, ErrUnsupported
	}
	return opener, nil
}

// startDetachedTmux runs `tmux new-session -d …` from the user's login
// shell. What the server inherited that a terminal must not (see
// pty.WithoutInherited) is unset first: a tmux server started here keeps
// its environment for every window it opens later, so the server's auth
// token and secrets would reach them all; a claude started with Claude
// Code's markers would count as another session's child, and TMUX would
// put the session on that server.
func (c *Controller) startDetachedTmux(ctx context.Context, req TabRequest) error {
	if len(req.Argv) < 2 || req.Argv[1] != "new-session" {
		return ErrUnsupported
	}
	argv := slices.Concat(req.Argv[:2], []string{"-d"}, req.Argv[2:])
	command := "cd " + shellquote.POSIX(req.Cwd) + " && " + shellWords(argv)
	// The names match [A-Za-z0-9_]+: nothing a shell reads specially.
	if names := pty.InheritedNames(os.Environ()); len(names) > 0 {
		command = "unset " + strings.Join(names, " ") + "; " + command
	}
	if _, err := c.output(ctx, tmuxStartTimeout, c.shell(), "-l", "-i", "-c", command); err != nil {
		return fmt.Errorf("terminal: tmux new-session: %w", err)
	}
	return nil
}

// TabTarget is the tab of a session whose claude process has ended.
type TabTarget struct {
	// App is the session's terminal app ID.
	App string
	// TTY is the claude process's tty: the tab's, or in tmux the pane's.
	TTY string
	// Tmux reports that the session ran in tmux: its pane is closed and
	// the terminal tab, which shows the tmux client, stays.
	Tmux bool
}

// CloseTab closes a session's tab after its claude process ended: in tmux
// its pane (kill-pane), else the terminal app's tab on its tty (iTerm2 and
// Terminal on macOS). It reports whether it closed one; a terminal that
// cannot close tabs, or a tab no longer there, is left as it is (false,
// nil). The caller decides that nothing else runs in the tab. Closing a
// tab moves windows, so it waits its turn with the other operations.
func (c *Controller) CloseTab(ctx context.Context, t TabTarget) (bool, error) {
	if t.TTY == "" {
		return false, nil
	}
	var closed bool
	err := c.oneAtATime(ctx, func() error {
		if t.Tmux {
			pane, err := c.tmuxTarget(ctx, t.TTY)
			if errors.Is(err, ErrNoTerminal) {
				return nil
			}
			if err != nil {
				return err
			}
			if err := c.command(ctx, c.tmuxBin, "kill-pane", "-t", pane.paneID); err != nil {
				return err
			}
			closed = true
			return nil
		}
		a, err := c.adapterFor(t.App)
		if err != nil {
			return nil
		}
		closer, ok := a.(tabCloser)
		if !ok {
			return nil
		}
		closed, err = closer.closeTab(ctx, c, t.TTY)
		return err
	})
	return closed, err
}

// shellWords quotes each word for a POSIX shell and joins them.
func shellWords(argv []string) string {
	words := make([]string, len(argv))
	for i, arg := range argv {
		words[i] = shellquote.POSIX(arg)
	}
	return strings.Join(words, " ")
}

func hasControl(s string) bool {
	return strings.IndexFunc(s, unicode.IsControl) >= 0
}

// defaultShell is the user's login shell: $SHELL, else /bin/sh.
func defaultShell() string {
	if shell := os.Getenv("SHELL"); shell != "" {
		return shell
	}
	return "/bin/sh"
}
