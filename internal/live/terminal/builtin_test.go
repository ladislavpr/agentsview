package terminal

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/live"
	"go.kenn.io/agentsview/internal/live/pty"
)

// fakeBuiltin is the server's built-in terminals: one per tty, recording
// what is written to each.
type fakeBuiltin struct {
	byTTY   map[string]string
	ended   bool
	mu      sync.Mutex
	written []string
}

func (f *fakeBuiltin) TerminalByTTY(tty string) (string, bool) {
	id, ok := f.byTTY[tty]
	return id, ok
}

func (f *fakeBuiltin) Write(_ context.Context, id string, data []byte) error {
	if f.ended {
		return pty.ErrEnded
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.written = append(f.written, id+":"+string(data))
	return nil
}

func newBuiltinController(t *testing.T, s live.Session) (*Controller, *fakeRunner, *fakeBuiltin, *[]time.Duration) {
	t.Helper()
	c, runner, pauses := newTestController(t, standardResponses(""), s)
	b := &fakeBuiltin{byTTY: map[string]string{"/dev/ttys005": "t5", "/dev/ttys003": "t3"}}
	c.builtin = b
	return c, runner, b, pauses
}

func TestBuiltinFocusAndRaiseNameTheTerminal(t *testing.T) {
	tests := []struct {
		name    string
		session live.Session
		op      func(*Controller) (Focused, error)
		want    string
		ran     []string
	}{
		{
			name:    "focus",
			session: session("s1", live.TerminalAppBuiltin, "Built-in terminal", false),
			op:      func(c *Controller) (Focused, error) { return c.Focus(t.Context(), "s1") },
			want:    "t5",
			ran:     []string{"ps -o tty= -o comm= -p 4242"},
		},
		{
			name:    "raise",
			session: session("s1", live.TerminalAppBuiltin, "Built-in terminal", false),
			op:      func(c *Controller) (Focused, error) { return c.Raise(t.Context(), "s1") },
			want:    "t5",
			ran:     []string{"ps -o tty= -o comm= -p 4242"},
		},
		{
			name:    "focus in tmux selects the pane in the terminal's client",
			session: session("s1", live.TerminalAppBuiltin, "Built-in terminal", true),
			op:      func(c *Controller) (Focused, error) { return c.Focus(t.Context(), "s1") },
			want:    "t3",
			ran: []string{
				"ps -o tty= -o comm= -p 4242",
				"tmux list-panes -a -F #{pane_tty}\t#{pane_id}\t#{session_name}\t#{window_index}",
				"tmux list-clients -F #{client_tty}\t#{client_pid}\t#{client_session}",
				"tmux select-window -t =main:1",
				"tmux select-pane -t %5",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, runner, _, _ := newBuiltinController(t, tt.session)
			focused, err := tt.op(c)
			require.NoError(t, err)
			assert.Equal(t, Focused{BuiltinTerminal: tt.want}, focused)
			assert.Equal(t, tt.ran, runner.lines(), "no AppleScript")
		})
	}
}

func TestBuiltinSendTextTypesThenPressesReturn(t *testing.T) {
	c, runner, b, pauses := newBuiltinController(t, session("s1", live.TerminalAppBuiltin, "Built-in terminal", false))
	require.NoError(t, c.SendText(t.Context(), "s1", "yes please\n"))
	assert.Equal(t, []string{"t5:yes please", "t5:\r"}, b.written)
	assert.Equal(t, []time.Duration{submitPause}, *pauses)
	assert.Equal(t, []string{"ps -o tty= -o comm= -p 4242"}, runner.lines(), "the process is checked first")
}

func TestBuiltinSendKey(t *testing.T) {
	tests := []struct{ key, want string }{
		{"return", "\r"},
		{"escape", "\x1b"},
		{"up", "\x1b[A"},
		{"down", "\x1b[B"},
		{"tab", "\t"},
		{"space", " "},
		{"y", "y"},
		{"2", "2"},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			c, _, b, _ := newBuiltinController(t, session("s1", live.TerminalAppBuiltin, "Built-in terminal", false))
			require.NoError(t, c.SendKey(t.Context(), "s1", tt.key))
			assert.Equal(t, []string{"t5:" + tt.want}, b.written)
		})
	}
}

func TestBuiltinRefuses(t *testing.T) {
	builtin := session("s1", live.TerminalAppBuiltin, "Built-in terminal", false)
	elsewhere := builtin
	elsewhere.Terminal.TTY = "/dev/ttys008"

	t.Run("no built-in terminals", func(t *testing.T) {
		c, _, _ := newTestController(t, standardResponses(""), builtin)
		_, err := c.Focus(t.Context(), "s1")
		require.ErrorIs(t, err, ErrNoTerminal)
		require.ErrorIs(t, c.SendKey(t.Context(), "s1", "y"), ErrNoTerminal)
	})
	t.Run("the process's tty is no built-in terminal's", func(t *testing.T) {
		c, _, b, _ := newBuiltinController(t, builtin)
		b.byTTY = map[string]string{"/dev/ttys008": "t8"}
		_, err := c.Focus(t.Context(), "s1")
		require.ErrorIs(t, err, ErrNoTerminal, "ps, not the snapshot, says where the process is")
		require.ErrorIs(t, c.SendText(t.Context(), "s1", "hi"), ErrNoTerminal)
		assert.Empty(t, b.written)
	})
	t.Run("the terminal ended", func(t *testing.T) {
		c, _, b, _ := newBuiltinController(t, elsewhere)
		b.ended = true
		require.ErrorIs(t, c.SendKey(t.Context(), "s1", "return"), ErrEnded)
	})
}
