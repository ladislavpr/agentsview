package server

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/config"
	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/live"
	"go.kenn.io/agentsview/internal/parser"
)

// liveTestSource returns whatever sessions the test sets.
type liveTestSource struct {
	mu       sync.Mutex
	sessions []live.Session
}

func (s *liveTestSource) Scan(context.Context) (live.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return live.Snapshot{Sessions: s.sessions, ScannedAt: time.Now().UTC()}, nil
}

func (s *liveTestSource) set(sessions ...live.Session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions = sessions
}

func liveTestSession(status live.Status) live.Session {
	return live.Session{
		ID:       "aaaaaaaa-0000-4000-8000-000000000001",
		PID:      101,
		Cwd:      "/work/alpha",
		Project:  "alpha",
		Status:   status,
		Preview:  live.Preview{LastTools: []live.ToolUse{}},
		Terminal: live.Terminal{App: "iterm", AppName: "iTerm2", TTY: "/dev/ttys001"},
	}
}

// newLiveFixture serves the live routes from src. Its monitor's clock runs
// an hour ahead, so every snapshot request scans.
func newLiveFixture(t *testing.T, src live.Source) *syncRouteFixture {
	t.Helper()
	f := newSyncRouteFixture(t)
	f.srv.live = live.NewMonitor(t.Context(), src,
		live.WithClock(func() time.Time { return time.Now().Add(time.Hour) }))
	return f
}

func TestLiveSessionsRoute(t *testing.T) {
	src := &liveTestSource{}
	src.set(liveTestSession(live.StatusWaiting))
	f := newLiveFixture(t, src)

	w := serveJSON(t, f.handler, http.MethodGet, "/api/v1/live/sessions", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Contains(t, body, "scanned_at")
	sessions, ok := body["sessions"].([]any)
	require.True(t, ok)
	require.Len(t, sessions, 1)
	session, ok := sessions[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "waiting", session["status"])
	assert.Equal(t, false, session["status_from_registry"])
	assert.Equal(t, map[string]any{"app": "iterm", "app_name": "iTerm2", "tty": "/dev/ttys001"}, session["terminal"])
	assert.NotContains(t, session, "branch", "unknown optional fields are omitted")
}

func TestLiveRoutesUnavailableOutsideLocalDaemon(t *testing.T) {
	readOnly := newRoutedTestServerWithStore(t, liveReadOnlyStore{})
	readOnly.live = live.NewMonitor(t.Context(), &liveTestSource{})

	detached := newLiveFixture(t, &liveTestSource{})
	require.NoError(t, detached.db.ClearHostSources(t.Context()))
	require.NoError(t, detached.db.EnableArchiveOnly(t.Context()))

	for _, path := range []string{"/api/v1/live/sessions", "/api/v1/live/events"} {
		t.Run("read-only "+path, func(t *testing.T) {
			w := serveGet(t, readOnly, path)
			assert.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
		})
		t.Run("detached "+path, func(t *testing.T) {
			w := serveJSON(t, detached.handler, http.MethodGet, path, nil)
			assert.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
		})
	}
}

type liveReadOnlyStore struct {
	db.Store
}

func (liveReadOnlyStore) ReadOnly() bool { return true }

func TestLiveEventsStreamsChanges(t *testing.T) {
	src := &liveTestSource{}
	src.set(liveTestSession(live.StatusIdle))
	f := newLiveFixture(t, src)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = "127.0.0.1:0"
		f.handler.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/live/events", nil)
	require.NoError(t, err)
	resp, err := ts.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"))
	assert.Empty(t, resp.Header.Get("Content-Encoding"))
	events := bufio.NewReader(resp.Body)

	first := readLiveEvent(t, events)
	require.Len(t, first.Sessions, 1)
	assert.Equal(t, live.StatusIdle, first.Sessions[0].Status)

	// A scan triggered by a list request reaches the stream when it changed.
	src.set(liveTestSession(live.StatusWorking))
	w := serveJSON(t, f.handler, http.MethodGet, "/api/v1/live/sessions", nil)
	require.Equal(t, http.StatusOK, w.Code)
	second := readLiveEvent(t, events)
	require.Len(t, second.Sessions, 1)
	assert.Equal(t, live.StatusWorking, second.Sessions[0].Status)
}

// readLiveEvent reads up to the next "sessions" event and decodes it.
func readLiveEvent(t *testing.T, r *bufio.Reader) live.Snapshot {
	t.Helper()
	event := ""
	for {
		raw, err := r.ReadString('\n')
		require.NoError(t, err)
		line := strings.TrimRight(raw, "\n")
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: ") && event == "sessions":
			var snap live.Snapshot
			require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &snap))
			return snap
		}
	}
}

func TestLivePathsStreamAndTakeQueryTokens(t *testing.T) {
	assert.True(t, isSSEPath("/api/v1/live/events"))
	assert.True(t, isStreamingPath("/api/v1/live/events"))
	assert.True(t, isSSEPath("/api/v1/live/approvals/events"))
	assert.True(t, isStreamingPath("/api/v1/live/approvals/events"))
	assert.False(t, isStreamingPath("/api/v1/live/approvals"))
	assert.False(t, isStreamingPath("/api/v1/live/sessions"))
}

func TestLiveClaudeDir(t *testing.T) {
	root := t.TempDir()
	cfg := config.Config{AgentDirs: map[parser.AgentType][]string{
		parser.AgentClaude: {filepath.Join(root, "elsewhere"), filepath.Join(root, ".claude", "projects")},
	}}
	assert.Equal(t, filepath.Join(root, ".claude"), liveClaudeDir(cfg))

	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(root, "config"))
	assert.Equal(t, filepath.Join(root, "config"), liveClaudeDir(config.Config{}))
}
