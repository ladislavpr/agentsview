package terminal

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"go.kenn.io/agentsview/internal/live"
)

// cmd is one command a test controller ran.
type cmd struct {
	name string
	args []string
}

// line is the command as one string, for commands whose arguments hold no
// script.
func (c cmd) line() string {
	return strings.Join(append([]string{c.name}, c.args...), " ")
}

// script is the AppleScript an osascript command ran.
func (c cmd) script() string {
	if c.name != "osascript" || len(c.args) != 2 {
		return ""
	}
	return c.args[1]
}

// fakeRunner records commands and answers them from respond. It never runs
// anything.
type fakeRunner struct {
	t       *testing.T
	respond func(name string, args []string) (string, error)

	mu   sync.Mutex
	cmds []cmd
}

func (f *fakeRunner) run(ctx context.Context, name string, args ...string) ([]byte, error) {
	_, hasDeadline := ctx.Deadline()
	assert.True(f.t, hasDeadline, "%s runs with a timeout", name)
	f.mu.Lock()
	f.cmds = append(f.cmds, cmd{name: name, args: append([]string(nil), args...)})
	f.mu.Unlock()
	if f.respond == nil {
		return nil, nil
	}
	out, err := f.respond(name, args)
	return []byte(out), err
}

func (f *fakeRunner) commands() []cmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]cmd(nil), f.cmds...)
}

// lines returns every command as a line, osascript ones as "osascript".
func (f *fakeRunner) lines() []string {
	var lines []string
	for _, c := range f.commands() {
		if c.name == "osascript" {
			lines = append(lines, "osascript")
			continue
		}
		lines = append(lines, c.line())
	}
	return lines
}

// scripts returns the AppleScripts run, in order.
func (f *fakeRunner) scripts() []string {
	var scripts []string
	for _, c := range f.commands() {
		if s := c.script(); s != "" {
			scripts = append(scripts, s)
		}
	}
	return scripts
}

type staticSessions []live.Session

func (s staticSessions) Snapshot(context.Context) (live.Snapshot, error) {
	return live.Snapshot{Sessions: s, ScannedAt: time.Now().UTC()}, nil
}

const (
	claudePID = 4242
	clientPID = 500
	psClaude  = "ttys005  /usr/local/bin/claude\n"
	tmuxPanes = "/dev/ttys009\t%1\tother\t0\n/dev/ttys005\t%5\tmain\t1\n"
	tmuxConns = "/dev/ttys003\t500\tmain\n"
)

// session returns a running session in app; tmux places it in tmux pane
// main:1.0.
func session(id, app, appName string, tmux bool) live.Session {
	s := live.Session{
		ID:       id,
		PID:      claudePID,
		Status:   live.StatusIdle,
		Terminal: live.Terminal{App: app, AppName: appName, TTY: "/dev/ttys005"},
	}
	if tmux {
		s.Terminal.TTY = "/dev/ttys003"
		s.Terminal.Tmux = &live.TmuxPane{Session: "main", Window: 1, Pane: 0}
	}
	return s
}

// standardResponses answers ps for the claude process, tmux's pane and
// client lists, and osascript with out.
func standardResponses(osascriptOut string) func(string, []string) (string, error) {
	return func(name string, args []string) (string, error) {
		switch {
		case name == "ps":
			return psClaude, nil
		case name == "tmux" && args[0] == "list-panes":
			return tmuxPanes, nil
		case name == "tmux" && args[0] == "list-clients":
			return tmuxConns, nil
		case name == "osascript":
			return osascriptOut, nil
		}
		return "", nil
	}
}

// newTestController returns a macOS controller over sessions whose commands
// go to a fake runner, and the pauses it took.
func newTestController(
	t *testing.T, respond func(string, []string) (string, error), sessions ...live.Session,
) (*Controller, *fakeRunner, *[]time.Duration) {
	t.Helper()
	runner := &fakeRunner{t: t, respond: respond}
	c := New(Config{Sessions: staticSessions(sessions), Run: runner.run})
	c.macOS = true
	c.tmuxBin = "tmux"
	c.kittenBin = "kitten"
	c.weztermBin = func() string { return "wezterm" }
	c.kittySocket = func() string { return "unix:/tmp/kitty-test" }
	c.cmuxSessionFile = func() string { return "" }
	var pauses []time.Duration
	c.sleep = func(_ context.Context, d time.Duration) error {
		pauses = append(pauses, d)
		return nil
	}
	return c, runner, &pauses
}

// errOf drops what Focus or Raise did, for tests that check only the error.
func errOf(_ Focused, err error) error { return err }
