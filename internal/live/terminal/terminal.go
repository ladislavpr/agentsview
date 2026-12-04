// Package terminal acts on running Claude Code sessions in the terminals
// that show them: it focuses or raises a session's window and types a
// reply or presses a key in it.
//
// A session is looked up by ID in the live snapshot, never by a process ID
// or tty a client sends, and its process is checked to still be claude
// before anything reaches its terminal. tmux panes are addressed through
// tmux; otherwise the session's terminal app is driven through its own CLI
// (kitty, WezTerm) or AppleScript (iTerm2, Terminal, cmux, and Ghostty,
// Warp and Alacritty through System Events). AppleScript runs only on
// macOS; elsewhere those terminals report ErrUnsupported.
package terminal

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"go.kenn.io/agentsview/internal/live"
)

var (
	// ErrInvalidKey reports a key SendKey does not press (see ValidKey).
	ErrInvalidKey = errors.New("invalid key: use return, escape, up, down, tab, space, or one letter or digit")
	// ErrInvalidText reports reply text that is empty or holds control
	// characters.
	ErrInvalidText = errors.New("invalid text: it must be non-empty and contain no control characters")
	// ErrNotFound reports an ID no running session has.
	ErrNotFound = errors.New("no running session has this ID")
	// ErrEnded reports a session whose claude process has ended.
	ErrEnded = errors.New("the session has ended")
	// ErrNoTerminal reports a session no known terminal shows: its
	// terminal is unknown, or its tmux session has no client attached.
	ErrNoTerminal = errors.New("no known terminal shows this session")
	// ErrUnsupported reports a terminal this platform cannot control.
	ErrUnsupported = errors.New("controlling this terminal is not supported on this platform")
)

const (
	// commandTimeout bounds each ps, tmux, open and WezTerm call.
	commandTimeout = 5 * time.Second
	// osascriptTimeout bounds each AppleScript run.
	osascriptTimeout = 10 * time.Second
	// kittenTimeout bounds each kitty remote-control call; kitty answers
	// on a local socket.
	kittenTimeout = 2 * time.Second
	// submitPause is how long tmux waits between typing a reply and
	// pressing Enter: in one burst Claude Code reads the text as a paste
	// and Enter only adds a newline.
	submitPause = 300 * time.Millisecond
)

// Sessions gives the current live snapshot; *live.Monitor is one.
type Sessions interface {
	Snapshot(ctx context.Context) (live.Snapshot, error)
}

// Config configures a Controller.
type Config struct {
	// Sessions is where sessions are looked up.
	Sessions Sessions
	// Run runs commands (ps, tmux, osascript, open, kitten, wezterm). It
	// runs the real executables when nil.
	Run live.Runner
	// Builtin is the server's built-in terminals; sessions in one are
	// refused with ErrNoTerminal when nil.
	Builtin Builtin
}

// Builtin is the server's built-in terminals; *pty.Host is one.
type Builtin interface {
	// TerminalByTTY returns the ID of the running built-in terminal on
	// tty.
	TerminalByTTY(tty string) (string, bool)
	// Write types data into a running terminal.
	Write(ctx context.Context, id string, data []byte) error
}

// Focused tells what Focus or Raise did.
type Focused struct {
	// BuiltinTerminal is the ID of the built-in terminal that shows the
	// session, for the app to show it in its own window; no OS window was
	// touched. Empty when the session's terminal app came forward.
	BuiltinTerminal string
}

// Controller acts on live sessions' terminals. Its operations run one at a
// time, in the order asked: focusing, raising and typing all move windows
// or depend on which window is in front, so one must not interleave with
// another. A raise asked for before the latest focus is dropped: the user
// went to the focused terminal since.
type Controller struct {
	sessions Sessions
	run      live.Runner
	builtin  Builtin

	// queue holds one token while an operation runs; waiters queue on it
	// in order.
	queue         chan struct{}
	focusRequests atomic.Uint64

	// The fields below default per platform; tests set them.
	// macOS enables what needs AppleScript or open(1).
	macOS           bool
	tmuxBin         string
	kittenBin       string
	weztermBin      func() string
	kittySocket     func() string
	cmuxSessionFile func() string
	shell           func() string
	sleep           func(ctx context.Context, d time.Duration) error
}

// New returns a Controller.
func New(cfg Config) *Controller {
	run := cfg.Run
	if run == nil {
		run = execRunner
	}
	return &Controller{
		sessions:        cfg.Sessions,
		run:             run,
		builtin:         cfg.Builtin,
		queue:           make(chan struct{}, 1),
		macOS:           isMacOS,
		tmuxBin:         defaultTmuxBin(),
		kittenBin:       "kitten",
		weztermBin:      defaultWeztermBin,
		kittySocket:     defaultKittySocket,
		cmuxSessionFile: defaultCmuxSessionFile,
		shell:           defaultShell,
		sleep:           sleepContext,
	}
}

// Focus brings the session's terminal window and tab to the front and
// activates the terminal app; in tmux it also selects the session's pane.
// A session outside any terminal but inside an app (an editor's Claude Code
// extension) brings that app forward. A session in a built-in terminal is
// for the app to show: Focus returns its terminal's ID.
func (c *Controller) Focus(ctx context.Context, id string) (Focused, error) {
	c.focusRequests.Add(1)
	var focused Focused
	err := c.oneAtATime(ctx, func() error {
		s, err := c.lookup(ctx, id)
		if err != nil {
			return err
		}
		if s.Terminal.App == live.TerminalAppBuiltin {
			focused.BuiltinTerminal, err = c.showBuiltin(ctx, s)
			return err
		}
		a, err := c.adapterFor(s.Terminal.App)
		if err != nil {
			if !errors.Is(err, ErrNoTerminal) || s.Terminal.Tmux != nil || s.Terminal.HostApp == "" || !c.macOS {
				return err
			}
			if _, err := c.place(ctx, s); err != nil {
				return err
			}
			// Without a folder, which could open a new window.
			return c.command(ctx, "open", "-a", s.Terminal.HostApp)
		}
		t, err := c.place(ctx, s)
		if err != nil {
			return err
		}
		if err := c.selectTmuxPane(ctx, t); err != nil {
			return err
		}
		return a.focus(ctx, c, t.tab())
	})
	return focused, err
}

// Raise brings the session's window to the front without activating its
// terminal app, so the keyboard stays where it is. It does nothing when the
// terminal cannot do that (only iTerm2 can), when the window is minimized
// or hidden, or when a focus was asked for since. In tmux the session's
// pane is selected only once its window was raised. For a session in a
// built-in terminal it returns the terminal's ID, as Focus does.
func (c *Controller) Raise(ctx context.Context, id string) (Focused, error) {
	focusesBefore := c.focusRequests.Load()
	var focused Focused
	err := c.oneAtATime(ctx, func() error {
		if c.focusRequests.Load() != focusesBefore {
			return nil
		}
		s, err := c.lookup(ctx, id)
		if err != nil {
			return err
		}
		if s.Terminal.App == live.TerminalAppBuiltin {
			focused.BuiltinTerminal, err = c.showBuiltin(ctx, s)
			return err
		}
		a, err := c.adapterFor(s.Terminal.App)
		if err != nil {
			return err
		}
		r, ok := a.(raiser)
		if !ok {
			return nil
		}
		t, err := c.place(ctx, s)
		if err != nil {
			return err
		}
		raised, err := r.raise(ctx, c, t.tab())
		if err != nil || !raised {
			return err
		}
		return c.selectTmuxPane(ctx, t)
	})
	return focused, err
}

// showBuiltin checks that the session's built-in terminal still shows it
// and returns the terminal's ID; in tmux it selects the session's pane.
func (c *Controller) showBuiltin(ctx context.Context, s live.Session) (string, error) {
	t, err := c.place(ctx, s)
	if err != nil {
		return "", err
	}
	id, err := c.builtinTerminal(t.tab())
	if err != nil {
		return "", err
	}
	if err := c.selectTmuxPane(ctx, t); err != nil {
		return "", err
	}
	return id, nil
}

// builtinTerminal returns the built-in terminal whose pty is t's tty.
func (c *Controller) builtinTerminal(t target) (string, error) {
	if c.builtin == nil {
		return "", ErrNoTerminal
	}
	id, ok := c.builtin.TerminalByTTY(t.tty)
	if !ok {
		return "", ErrNoTerminal
	}
	return id, nil
}

// SendText types text into the session and presses Enter. A trailing
// newline is dropped; other control characters are refused with
// ErrInvalidText.
func (c *Controller) SendText(ctx context.Context, id, text string) error {
	text, ok := replyText(text)
	if !ok {
		return ErrInvalidText
	}
	return c.oneAtATime(ctx, func() error {
		a, t, err := c.inputTarget(ctx, id)
		if err != nil {
			return err
		}
		if t.tmux != nil {
			// tmux types into the pane whether or not a terminal shows
			// it. -l sends the text literally, so a word like "Enter" in
			// it is not a key, and -- keeps text starting with "-" from
			// reading as a flag.
			if err := c.command(ctx, c.tmuxBin, "send-keys", "-t", t.tmux.paneID, "-l", "--", text); err != nil {
				return err
			}
			if err := c.sleep(ctx, submitPause); err != nil {
				return err
			}
			return c.command(ctx, c.tmuxBin, "send-keys", "-t", t.tmux.paneID, "Enter")
		}
		return a.sendText(ctx, c, t, text)
	})
}

// tmuxKeys maps named keys to tmux key names; letters and digits are sent
// as they are.
var tmuxKeys = map[string]string{
	"return": "Enter", "escape": "Escape", "up": "Up", "down": "Down", "tab": "Tab", "space": "Space",
}

// SendKey presses one key in the session; see ValidKey for the keys.
func (c *Controller) SendKey(ctx context.Context, id, key string) error {
	if !ValidKey(key) {
		return ErrInvalidKey
	}
	return c.oneAtATime(ctx, func() error {
		a, t, err := c.inputTarget(ctx, id)
		if err != nil {
			return err
		}
		if t.tmux != nil {
			name, ok := tmuxKeys[key]
			if !ok {
				name = key
			}
			return c.command(ctx, c.tmuxBin, "send-keys", "-t", t.tmux.paneID, name)
		}
		return a.sendKey(ctx, c, t, key)
	})
}

// inputTarget resolves a session to type into: a tmux pane, which takes
// input with or without a terminal showing it, else its terminal's
// adapter.
func (c *Controller) inputTarget(ctx context.Context, id string) (adapter, target, error) {
	s, err := c.lookup(ctx, id)
	if err != nil {
		return nil, target{}, err
	}
	var a adapter
	if s.Terminal.Tmux == nil {
		if a, err = c.adapterFor(s.Terminal.App); err != nil {
			return nil, target{}, err
		}
	}
	t, err := c.place(ctx, s)
	if err != nil {
		return nil, target{}, err
	}
	return a, t, nil
}

// oneAtATime runs op once every operation asked for before it finished.
func (c *Controller) oneAtATime(ctx context.Context, op func() error) error {
	select {
	case c.queue <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-c.queue }()
	return op()
}

// target is a resolved session: where its process shows right now.
type target struct {
	app, appName string
	pid          int
	// tty is the claude process's tty (the pane's in tmux).
	tty     string
	hostApp string
	tmux    *tmuxTarget
}

type tmuxTarget struct {
	paneID    string
	session   string
	window    int
	clientTTY string
	clientPID int
}

// tab is the target as its terminal app sees it: in tmux the terminal tab
// is the tmux client's.
func (t target) tab() target {
	if t.tmux != nil && t.tmux.clientTTY != "" {
		t.tty = t.tmux.clientTTY
	}
	return t
}

// pids are the processes a terminal app may know the session by: the
// claude process, and in tmux the client.
func (t target) pids() []int {
	pids := []int{t.pid}
	if t.tmux != nil && t.tmux.clientPID > 0 {
		pids = append(pids, t.tmux.clientPID)
	}
	return pids
}

// lookup finds the session in the live snapshot.
func (c *Controller) lookup(ctx context.Context, id string) (live.Session, error) {
	snap, err := c.sessions.Snapshot(ctx)
	if err != nil {
		return live.Session{}, fmt.Errorf("terminal: live sessions: %w", err)
	}
	for _, s := range snap.Sessions {
		if s.ID != id {
			continue
		}
		if s.Status == live.StatusFinished {
			return live.Session{}, ErrEnded
		}
		return s, nil
	}
	return live.Session{}, ErrNotFound
}

// place checks the session's process now: it must still be claude, and its
// tty and tmux pane are read afresh, since the snapshot's placement can be
// older than the last pane change.
func (c *Controller) place(ctx context.Context, s live.Session) (target, error) {
	tty, err := c.claudeTTY(ctx, s.PID)
	if err != nil {
		return target{}, err
	}
	t := target{
		app:     s.Terminal.App,
		appName: s.Terminal.AppName,
		pid:     s.PID,
		tty:     tty,
		hostApp: s.Terminal.HostApp,
	}
	if s.Terminal.Tmux != nil {
		if tty == "" {
			return target{}, ErrNoTerminal
		}
		if t.tmux, err = c.tmuxTarget(ctx, tty); err != nil {
			return target{}, err
		}
	}
	return t, nil
}

// claudeTTY returns the tty of pid, checking that pid still runs claude.
func (c *Controller) claudeTTY(ctx context.Context, pid int) (string, error) {
	out, err := c.output(ctx, commandTimeout, "ps", "-o", "tty=", "-o", "comm=", "-p", strconv.Itoa(pid))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		// ps exits 1 when no such process runs.
		return "", ErrEnded
	}
	fields := strings.Fields(strings.TrimSpace(string(out)))
	if len(fields) < 2 {
		return "", ErrEnded
	}
	comm := strings.Join(fields[1:], " ")
	if i := strings.LastIndex(comm, "/"); i >= 0 {
		comm = comm[i+1:]
	}
	if comm != "claude" {
		return "", ErrEnded
	}
	return normalizeTTY(fields[0]), nil
}

// normalizeTTY turns a ps or tmux tty into a device path; "?" and "??" (no
// terminal) become empty.
func normalizeTTY(tty string) string {
	tty = strings.TrimSpace(tty)
	if tty == "" || tty == "?" || tty == "??" {
		return ""
	}
	if strings.HasPrefix(tty, "/dev/") {
		return tty
	}
	return "/dev/" + tty
}

// output runs a command bounded by timeout and returns its output.
func (c *Controller) output(ctx context.Context, timeout time.Duration, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return c.run(ctx, name, args...)
}

// command runs a command bounded by commandTimeout. Its error names the
// command but none of its arguments, which may hold a reply.
func (c *Controller) command(ctx context.Context, name string, args ...string) error {
	if _, err := c.output(ctx, commandTimeout, name, args...); err != nil {
		return fmt.Errorf("terminal: %s: %w", commandName(name), err)
	}
	return nil
}

// osascript runs an AppleScript and returns what it printed.
func (c *Controller) osascript(ctx context.Context, script string) (string, error) {
	out, err := c.output(ctx, osascriptTimeout, "osascript", "-e", script)
	if err != nil {
		return "", fmt.Errorf("terminal: osascript: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func commandName(name string) string {
	if _, base, ok := strings.CutLast(name, "/"); ok {
		return base
	}
	return name
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
