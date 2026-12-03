package terminal

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/live"
)

func TestOperationsRefuse(t *testing.T) {
	iterm := session("s1", "iterm", "iTerm2", false)
	finished := session("s1", "iterm", "iTerm2", false)
	finished.Status = live.StatusFinished
	unknown := session("s1", "unknown", "Unknown", false)
	detached := session("s1", "unknown", "Unknown", true)
	psSays := func(out string, err error) func(string, []string) (string, error) {
		return func(name string, args []string) (string, error) {
			if name == "ps" {
				return out, err
			}
			return standardResponses("")(name, args)
		}
	}

	tests := []struct {
		name     string
		session  live.Session
		respond  func(string, []string) (string, error)
		notMacOS bool
		op       func(*Controller) error
		want     error
		// ran is the commands that ran before the refusal.
		ran []string
	}{
		{
			name:    "unknown id",
			session: iterm,
			op:      func(c *Controller) error { return errOf(c.Focus(t.Context(), "other")) },
			want:    ErrNotFound,
		},
		{
			name:    "finished session",
			session: finished,
			op:      func(c *Controller) error { return c.SendKey(t.Context(), "s1", "return") },
			want:    ErrEnded,
		},
		{
			name:    "process gone",
			session: iterm,
			respond: psSays("", errors.New("exit status 1")),
			op:      func(c *Controller) error { return c.SendText(t.Context(), "s1", "hi") },
			want:    ErrEnded,
			ran:     []string{"ps -o tty= -o comm= -p 4242"},
		},
		{
			name:    "pid reused by another program",
			session: iterm,
			respond: psSays("ttys005 /bin/zsh\n", nil),
			op:      func(c *Controller) error { return c.SendKey(t.Context(), "s1", "y") },
			want:    ErrEnded,
			ran:     []string{"ps -o tty= -o comm= -p 4242"},
		},
		{
			name:    "unknown terminal",
			session: unknown,
			op:      func(c *Controller) error { return c.SendText(t.Context(), "s1", "hi") },
			want:    ErrNoTerminal,
		},
		{
			name:    "focus in a detached tmux session",
			session: detached,
			op:      func(c *Controller) error { return errOf(c.Focus(t.Context(), "s1")) },
			want:    ErrNoTerminal,
		},
		{
			name:    "raise in an unknown terminal",
			session: unknown,
			op:      func(c *Controller) error { return errOf(c.Raise(t.Context(), "s1")) },
			want:    ErrNoTerminal,
		},
		{
			name:     "AppleScript terminal off macOS",
			session:  iterm,
			notMacOS: true,
			op:       func(c *Controller) error { return errOf(c.Focus(t.Context(), "s1")) },
			want:     ErrUnsupported,
		},
		{
			name:    "invalid key",
			session: iterm,
			op:      func(c *Controller) error { return c.SendKey(t.Context(), "s1", `" & do shell script "id`) },
			want:    ErrInvalidKey,
		},
		{
			name:    "control character in text",
			session: iterm,
			op:      func(c *Controller) error { return c.SendText(t.Context(), "s1", "yes\x03") },
			want:    ErrInvalidText,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			respond := tt.respond
			if respond == nil {
				respond = standardResponses("")
			}
			c, runner, _ := newTestController(t, respond, tt.session)
			c.macOS = !tt.notMacOS
			require.ErrorIs(t, tt.op(c), tt.want)
			assert.Equal(t, tt.ran, runner.lines())
		})
	}
}

func TestTmuxSendText(t *testing.T) {
	c, runner, pauses := newTestController(t, standardResponses(""), session("s1", "iterm", "iTerm2", true))

	require.NoError(t, c.SendText(t.Context(), "s1", "-run Enter now\n"))

	// The text goes literally (a word like "Enter" is not a key), then
	// Enter after a pause, by pane ID; no terminal is involved.
	assert.Equal(t, []string{
		"ps -o tty= -o comm= -p 4242",
		"tmux list-panes -a -F #{pane_tty}\t#{pane_id}\t#{session_name}\t#{window_index}",
		"tmux list-clients -F #{client_tty}\t#{client_pid}\t#{client_session}",
		"tmux send-keys -t %5 -l -- -run Enter now",
		"tmux send-keys -t %5 Enter",
	}, runner.lines())
	assert.Equal(t, []time.Duration{submitPause}, *pauses)
}

func TestTmuxSendKey(t *testing.T) {
	tests := []struct{ key, want string }{
		{"return", "Enter"},
		{"escape", "Escape"},
		{"up", "Up"},
		{"down", "Down"},
		{"tab", "Tab"},
		{"space", "Space"},
		{"y", "y"},
		{"2", "2"},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			// A detached tmux session still takes keys.
			c, runner, _ := newTestController(t, standardResponses(""), session("s1", "unknown", "Unknown", true))
			require.NoError(t, c.SendKey(t.Context(), "s1", tt.key))
			lines := runner.lines()
			require.NotEmpty(t, lines)
			assert.Equal(t, "tmux send-keys -t %5 "+tt.want, lines[len(lines)-1])
		})
	}
}

func TestFocusInTmuxSelectsThePaneThenTheClientsTab(t *testing.T) {
	c, runner, _ := newTestController(t, standardResponses(""), session("s1", "iterm", "iTerm2", true))

	require.NoError(t, errOf(c.Focus(t.Context(), "s1")))

	lines := runner.lines()
	require.Len(t, lines, 6)
	assert.Equal(t, []string{"tmux select-window -t =main:1", "tmux select-pane -t %5", "osascript"}, lines[3:])
	assert.Contains(t, runner.scripts()[0], `if tty of aSession is "/dev/ttys003" then`, "the client's tab, not the pane's tty")
}

func TestFocusBringsTheHostAppForward(t *testing.T) {
	s := session("s1", "unknown", "Unknown", false)
	s.Terminal.HostApp = "/Applications/Some Editor.app"
	c, runner, _ := newTestController(t, standardResponses(""), s)

	require.NoError(t, errOf(c.Focus(t.Context(), "s1")))

	// Without a folder, which could open a new window.
	assert.Equal(t, []cmd{
		{"ps", []string{"-o", "tty=", "-o", "comm=", "-p", "4242"}},
		{"open", []string{"-a", "/Applications/Some Editor.app"}},
	}, runner.commands())
}

func TestRaise(t *testing.T) {
	tests := []struct {
		name    string
		session live.Session
		printed string
		want    []string
	}{
		{
			name:    "iTerm in tmux: the pane is selected once the window was raised",
			session: session("s1", "iterm", "iTerm2", true),
			printed: "true\n",
			want: []string{
				"ps -o tty= -o comm= -p 4242",
				"tmux list-panes -a -F #{pane_tty}\t#{pane_id}\t#{session_name}\t#{window_index}",
				"tmux list-clients -F #{client_tty}\t#{client_pid}\t#{client_session}",
				"osascript",
				"tmux select-window -t =main:1",
				"tmux select-pane -t %5",
			},
		},
		{
			name:    "iTerm in tmux: the pane is left alone when the window was not raised",
			session: session("s1", "iterm", "iTerm2", true),
			printed: "false\n",
			want: []string{
				"ps -o tty= -o comm= -p 4242",
				"tmux list-panes -a -F #{pane_tty}\t#{pane_id}\t#{session_name}\t#{window_index}",
				"tmux list-clients -F #{client_tty}\t#{client_pid}\t#{client_session}",
				"osascript",
			},
		},
		{
			name:    "Terminal cannot raise without activating",
			session: session("s1", "terminal-app", "Terminal", true),
		},
		{
			name:    "Ghostty cannot raise without activating",
			session: session("s1", "ghostty", "Ghostty", false),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, runner, _ := newTestController(t, standardResponses(tt.printed), tt.session)
			require.NoError(t, errOf(c.Raise(t.Context(), "s1")))
			assert.Equal(t, tt.want, runner.lines())
		})
	}
}

// blockingRunner answers like standardResponses, but each osascript call
// waits for a release.
type blockingRunner struct {
	*fakeRunner
	release chan struct{}
}

func (b *blockingRunner) run(ctx context.Context, name string, args ...string) ([]byte, error) {
	out, err := b.fakeRunner.run(ctx, name, args...)
	if name == "osascript" {
		<-b.release
	}
	return out, err
}

func newBlockingController(t *testing.T) (*Controller, *blockingRunner) {
	t.Helper()
	c, runner, _ := newTestController(t, standardResponses("true"),
		session("a", "iterm", "iTerm2", false), session("b", "iterm", "iTerm2", false))
	b := &blockingRunner{fakeRunner: runner, release: make(chan struct{})}
	c.run = b.run
	return c, b
}

// kinds tells which scripts focused (activate) and which raised.
func kinds(scripts []string) []string {
	var kinds []string
	for _, s := range scripts {
		if strings.HasPrefix(s, "if application id") {
			kinds = append(kinds, "raise")
		} else {
			kinds = append(kinds, "focus")
		}
	}
	return kinds
}

func TestRaiseOvertakenByAFocusIsDropped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, runner := newBlockingController(t)
		var wg sync.WaitGroup
		// A focus holds the queue; a raise asked for behind it, then
		// another focus asked for after the raise.
		wg.Go(func() { assert.NoError(t, errOf(c.Focus(t.Context(), "a"))) })
		synctest.Wait()
		wg.Go(func() { assert.NoError(t, errOf(c.Raise(t.Context(), "b"))) })
		synctest.Wait()
		wg.Go(func() { assert.NoError(t, errOf(c.Focus(t.Context(), "a"))) })
		synctest.Wait()
		close(runner.release)
		wg.Wait()

		assert.Equal(t, []string{"focus", "focus"}, kinds(runner.scripts()))
	})
}

func TestFocusWaitsForARunningRaise(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, runner := newBlockingController(t)
		var wg sync.WaitGroup
		wg.Go(func() { assert.NoError(t, errOf(c.Raise(t.Context(), "b"))) })
		synctest.Wait()
		wg.Go(func() { assert.NoError(t, errOf(c.Focus(t.Context(), "a"))) })
		synctest.Wait()
		assert.Equal(t, []string{"raise"}, kinds(runner.scripts()), "the focus waits")

		close(runner.release)
		wg.Wait()
		assert.Equal(t, []string{"raise", "focus"}, kinds(runner.scripts()))
	})
}

func TestQueuedOperationGivesUpWithItsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, runner := newBlockingController(t)
		var wg sync.WaitGroup
		wg.Go(func() { assert.NoError(t, errOf(c.Focus(t.Context(), "a"))) })
		synctest.Wait()

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		require.ErrorIs(t, c.SendKey(ctx, "b", "return"), context.Canceled)

		close(runner.release)
		wg.Wait()
	})
}
