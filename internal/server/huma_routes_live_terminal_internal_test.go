package server

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/live"
	"go.kenn.io/agentsview/internal/live/terminal"
)

// liveTerminalRunner answers ps and tmux for a claude process in tmux pane
// %5, and records commands without running any.
type liveTerminalRunner struct {
	mu    sync.Mutex
	lines []string
}

func (r *liveTerminalRunner) run(_ context.Context, name string, args ...string) ([]byte, error) {
	name = filepath.Base(name)
	r.mu.Lock()
	r.lines = append(r.lines, strings.Join(append([]string{name}, args...), " "))
	r.mu.Unlock()
	switch {
	case name == "ps" && args[len(args)-1] == "101":
		return []byte("ttys005 claude\n"), nil
	case name == "ps":
		return nil, errors.New("exit status 1")
	case name == "tmux" && args[0] == "list-panes":
		return []byte("/dev/ttys005\t%5\tmain\t1\n"), nil
	}
	return nil, nil
}

func (r *liveTerminalRunner) sent() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var sent []string
	for _, line := range r.lines {
		if strings.HasPrefix(line, "tmux send-keys") {
			sent = append(sent, line)
		}
	}
	return sent
}

// newLiveTerminalFixture serves the live routes, terminal routes included,
// with a controller whose commands go to a recording runner.
func newLiveTerminalFixture(t *testing.T, sessions ...live.Session) (*syncRouteFixture, *liveTerminalRunner) {
	t.Helper()
	src := &liveTestSource{}
	src.set(sessions...)
	f := newLiveFixture(t, src)
	runner := &liveTerminalRunner{}
	f.srv.liveTerminal = terminal.New(terminal.Config{Sessions: f.srv.live, Run: runner.run})
	registerLiveTerminalRoutesForTest(f.srv)
	return f, runner
}

// registerLiveTerminalRoutesForTest adds the terminal routes to a server
// whose live group does not register them yet.
func registerLiveTerminalRoutesForTest(s *Server) {
	group := huma.NewGroup(s.api, "/api/v1/live")
	configureRouteGroup(group, "Live")
	s.registerLiveTerminalRoutes(group)
}

func liveTmuxSession() live.Session {
	s := liveTestSession(live.StatusWaiting)
	s.Terminal = live.Terminal{App: "unknown", AppName: "Unknown", Tmux: &live.TmuxPane{Session: "main", Window: 1}}
	return s
}

func TestLiveTerminalRoutes(t *testing.T) {
	const id = "aaaaaaaa-0000-4000-8000-000000000001"
	path := func(action string) string { return "/api/v1/live/sessions/" + id + "/" + action }
	gone := liveTmuxSession()
	gone.ID, gone.PID = "gone", 999
	noTerminal := liveTestSession(live.StatusIdle)
	noTerminal.ID = "elsewhere"
	noTerminal.Terminal = live.Terminal{App: "unknown", AppName: "Unknown"}

	tests := []struct {
		name     string
		path     string
		body     any
		want     int
		wantSent []string
	}{
		{
			name: "text in tmux",
			path: path("text"),
			body: map[string]string{"text": "run the tests\n"},
			want: http.StatusNoContent,
			wantSent: []string{
				"tmux send-keys -t %5 -l -- run the tests",
				"tmux send-keys -t %5 Enter",
			},
		},
		{
			name:     "key in tmux",
			path:     path("key"),
			body:     map[string]string{"key": "escape"},
			want:     http.StatusNoContent,
			wantSent: []string{"tmux send-keys -t %5 Escape"},
		},
		{name: "invalid key", path: path("key"), body: map[string]string{"key": "rm -rf"}, want: http.StatusBadRequest},
		{name: "empty text", path: path("text"), body: map[string]string{"text": ""}, want: http.StatusBadRequest},
		{name: "control character", path: path("text"), body: map[string]string{"text": "a\x1bb"}, want: http.StatusBadRequest},
		{name: "unknown session", path: "/api/v1/live/sessions/nope/focus", want: http.StatusNotFound},
		{name: "ended process", path: "/api/v1/live/sessions/gone/key", body: map[string]string{"key": "y"}, want: http.StatusConflict},
		{name: "no terminal", path: "/api/v1/live/sessions/elsewhere/raise", want: http.StatusConflict},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, runner := newLiveTerminalFixture(t, liveTmuxSession(), gone, noTerminal)
			w := serveJSON(t, f.handler, http.MethodPost, tt.path, tt.body)
			require.Equal(t, tt.want, w.Code, w.Body.String())
			assert.Equal(t, tt.wantSent, runner.sent())
		})
	}
}

func TestLiveTerminalRoutesUnavailableOutsideLocalDaemon(t *testing.T) {
	readOnly := newRoutedTestServerWithStore(t, liveReadOnlyStore{})
	readOnly.live = live.NewMonitor(t.Context(), &liveTestSource{})
	readOnlyRunner := &liveTerminalRunner{}
	readOnly.liveTerminal = terminal.New(terminal.Config{Sessions: readOnly.live, Run: readOnlyRunner.run})
	registerLiveTerminalRoutesForTest(readOnly)

	detached, detachedRunner := newLiveTerminalFixture(t, liveTmuxSession())
	require.NoError(t, detached.db.ClearHostSources(t.Context()))
	require.NoError(t, detached.db.EnableArchiveOnly(t.Context()))

	bodies := map[string]any{"focus": nil, "raise": nil, "text": map[string]string{"text": "hi"}, "key": map[string]string{"key": "y"}}
	for action, body := range bodies {
		path := "/api/v1/live/sessions/aaaaaaaa-0000-4000-8000-000000000001/" + action
		t.Run("read-only "+action, func(t *testing.T) {
			w := serveJSON(t, readOnly.mux, http.MethodPost, path, body)
			assert.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
		})
		t.Run("detached "+action, func(t *testing.T) {
			w := serveJSON(t, detached.handler, http.MethodPost, path, body)
			assert.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
		})
	}
	assert.Empty(t, readOnlyRunner.lines, "nothing runs")
	assert.Empty(t, detachedRunner.lines, "nothing runs")
}
