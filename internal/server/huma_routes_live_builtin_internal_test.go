//go:build !windows

package server

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/config"
	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/dbtest"
	"go.kenn.io/agentsview/internal/live"
	"go.kenn.io/agentsview/internal/live/pty"
	"go.kenn.io/agentsview/internal/live/terminal"
	"go.kenn.io/agentsview/internal/parser"
)

const builtinTestSessionID = "bbbbbbbb-0000-4000-8000-000000000002"

// builtinTestShell stands in for the user's shell: it prints the command it
// was asked to run instead of running it, then echoes each line typed. No
// test starts Claude Code.
const builtinTestShell = `#!/bin/sh
printf 'ran: %s\n' "$4"
while read -r line; do printf 'got: %s\n' "$line"; done
`

// builtinFixture is a full server, listening on loopback, whose built-in
// terminals run builtinTestShell and whose live sessions come from src.
type builtinFixture struct {
	srv       *Server
	db        *db.DB
	src       *liveTestSource
	dataDir   string
	claudeDir string
	url       string
	origin    string
}

func newBuiltinFixture(t *testing.T, opts ...func(*config.Config)) *builtinFixture {
	t.Helper()
	dir := t.TempDir()
	claudeDir := filepath.Join(dir, "claude")
	shell := filepath.Join(dir, "shell")
	require.NoError(t, os.WriteFile(shell, []byte(builtinTestShell), 0o700))

	ts := httptest.NewUnstartedServer(nil)
	port := ts.Listener.Addr().(*net.TCPAddr).Port
	database := dbtest.OpenTestDBAt(t, filepath.Join(dir, "test.db"))
	cfg := config.Config{
		Host:         "127.0.0.1",
		Port:         port,
		DataDir:      dir,
		DBPath:       filepath.Join(dir, "test.db"),
		WriteTimeout: 30 * time.Second,
		AgentDirs:    map[parser.AgentType][]string{parser.AgentClaude: {filepath.Join(claudeDir, "projects")}},
	}
	for _, opt := range opts {
		opt(&cfg)
	}
	srv := New(cfg, database, nil, WithDataDir(dir), func(s *Server) {
		s.builtin = s.newLiveBuiltin(claudeDir, pty.Config{
			Shell: shell,
			Env:   []string{"PATH=/usr/bin:/bin", "HOME=" + dir},
		})
	})
	src := &liveTestSource{}
	srv.live = live.NewMonitor(t.Context(), src,
		live.WithClock(func() time.Time { return time.Now().Add(time.Hour) }))
	srv.builtin.source = src
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), socketHangGuard)
		defer cancel()
		assert.NoError(t, srv.builtin.host.Shutdown(ctx))
	})
	ts.Config.Handler = srv.Handler()
	ts.Start()
	t.Cleanup(ts.Close)
	return &builtinFixture{
		srv: srv, db: database, src: src, dataDir: dir, claudeDir: claudeDir,
		url: ts.URL, origin: "http://127.0.0.1:" + strconv.Itoa(port),
	}
}

// do sends a request from the app's own origin and returns the status and
// body.
func (f *builtinFixture) do(t *testing.T, method, path string, body any) (int, []byte) {
	t.Helper()
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		require.NoError(t, err)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, f.url+path, bytes.NewReader(payload))
	require.NoError(t, err)
	req.Header.Set("Origin", f.origin)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, data
}

func (f *builtinFixture) open(t *testing.T, body map[string]string) pty.Info {
	t.Helper()
	status, data := f.do(t, http.MethodPost, "/api/v1/live/terminals", body)
	require.Equal(t, http.StatusCreated, status, string(data))
	var info pty.Info
	require.NoError(t, json.Unmarshal(data, &info))
	return info
}

// writeTranscript records sessionID as having run in cwd.
func (f *builtinFixture) writeTranscript(t *testing.T, sessionID, cwd string) {
	t.Helper()
	line, err := json.Marshal(map[string]any{"type": "user", "cwd": cwd})
	require.NoError(t, err)
	dbtest.WriteTestFile(t, filepath.Join(f.claudeDir, "projects", live.ProjectDirName(cwd), sessionID+".jsonl"),
		append(line, '\n'))
}

// waitTerminalOutput waits until a terminal's output contains want.
func waitTerminalOutput(t *testing.T, host *pty.Host, id, want string) {
	t.Helper()
	att, err := host.Attach(id, 0)
	require.NoError(t, err)
	defer att.Detach()
	output := string(att.Replay)
	timeout := time.After(socketHangGuard)
	for !strings.Contains(output, want) {
		select {
		case ev, ok := <-att.Events:
			require.True(t, ok, "output so far: %q", output)
			output += string(ev.Output)
		case <-timeout:
			require.FailNow(t, "terminal output never arrived", "want %q, got %q", want, output)
		}
	}
}

func TestLiveBuiltinRoutesRefuseBadRequests(t *testing.T) {
	f := newBuiltinFixture(t)
	tests := []struct {
		name     string
		method   string
		path     string
		body     any
		want     int
		wantCode string
	}{
		{name: "start without cwd", method: http.MethodPost, path: "/api/v1/live/terminals", body: map[string]string{"command": "claude"}, want: http.StatusBadRequest},
		{name: "start in a relative folder", method: http.MethodPost, path: "/api/v1/live/terminals", body: map[string]string{"command": "claude", "cwd": "work"}, want: http.StatusBadRequest},
		{name: "start in a missing folder", method: http.MethodPost, path: "/api/v1/live/terminals", body: map[string]string{"command": "claude", "cwd": "/nonexistent/folder"}, want: http.StatusBadRequest},
		{name: "a command of the client's", method: http.MethodPost, path: "/api/v1/live/terminals", body: map[string]string{"command": "rm -rf /"}, want: http.StatusBadRequest},
		{name: "resume a malformed ID", method: http.MethodPost, path: "/api/v1/live/terminals", body: map[string]string{"command": "resume", "session_id": "../x"}, want: http.StatusBadRequest},
		{name: "resume without a transcript", method: http.MethodPost, path: "/api/v1/live/terminals", body: map[string]string{"command": "resume", "session_id": builtinTestSessionID}, want: http.StatusNotFound},
		{name: "close an unknown terminal", method: http.MethodDelete, path: "/api/v1/live/terminals/nope", want: http.StatusNotFound},
		{name: "socket of an unknown terminal", method: http.MethodGet, path: "/api/v1/live/terminals/nope/socket", want: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, data := f.do(t, tt.method, tt.path, tt.body)
			assert.Equal(t, tt.want, status, string(data))
		})
	}
	assert.Empty(t, f.srv.builtin.host.List())
}

func TestLiveBuiltinTerminalLifecycle(t *testing.T) {
	f := newBuiltinFixture(t)
	cwd := t.TempDir()
	info := f.open(t, map[string]string{"command": "claude", "cwd": cwd})
	assert.Equal(t, cwd, info.Cwd)
	assert.Equal(t, filepath.Base(cwd), info.Title)
	waitTerminalOutput(t, f.srv.builtin.host, info.ID, "ran: claude")

	status, data := f.do(t, http.MethodGet, "/api/v1/live/terminals", nil)
	require.Equal(t, http.StatusOK, status, string(data))
	var list liveTerminalsResponse
	require.NoError(t, json.Unmarshal(data, &list))
	require.Len(t, list.Terminals, 1)
	assert.Equal(t, info.ID, list.Terminals[0].ID)

	// A session on the terminal's tty: focus names the terminal. ps is
	// answered as if claude ran there.
	session := liveTestSession(live.StatusIdle)
	session.Terminal = live.Terminal{App: live.TerminalAppBuiltin, TTY: info.TTY, ID: info.ID}
	f.src.set(session)
	f.srv.liveTerminal = terminal.New(terminal.Config{
		Sessions: f.srv.live,
		Builtin:  f.srv.builtin.host,
		Run: func(_ context.Context, name string, _ ...string) ([]byte, error) {
			if filepath.Base(name) != "ps" {
				return nil, nil
			}
			return []byte(strings.TrimPrefix(info.TTY, "/dev/") + " claude\n"), nil
		},
	})
	status, data = f.do(t, http.MethodPost, "/api/v1/live/sessions/"+session.ID+"/focus", nil)
	require.Equal(t, http.StatusOK, status, string(data))
	assert.JSONEq(t, `{"builtin_terminal":"`+info.ID+`"}`, string(data))

	socketURL := "ws" + strings.TrimPrefix(f.url, "http") + "/api/v1/live/terminals/" + info.ID + "/socket"
	ctx, cancel := context.WithTimeout(t.Context(), socketHangGuard)
	defer cancel()

	_, refused, err := websocket.Dial(ctx, socketURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": {"https://elsewhere.example"}},
	})
	require.Error(t, err)
	require.NotNil(t, refused)
	_ = refused.Body.Close()
	assert.Equal(t, http.StatusForbidden, refused.StatusCode)

	conn, resp, err := websocket.Dial(ctx, socketURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": {f.origin}, "Accept-Encoding": {"gzip"}},
	})
	require.NoError(t, err)
	if resp.Body != nil {
		_ = resp.Body.Close()
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	r := &socketReader{t: t, ctx: ctx, conn: conn}
	var hello liveSocketHello
	r.next(&hello)
	assert.Equal(t, info.ID, hello.Terminal.ID)
	r.waitOutput("ran: claude")
	sendSocketJSON(t, ctx, conn, liveSocketClientMessage{Type: "input", Data: "hello\r"})
	r.waitOutput("got: hello")

	status, data = f.do(t, http.MethodDelete, "/api/v1/live/terminals/"+info.ID, nil)
	require.Equal(t, http.StatusNoContent, status, string(data))
	for {
		var ev liveSocketEvent
		r.next(&ev)
		if ev.Type == "closed" {
			break
		}
	}
	assert.Empty(t, f.srv.builtin.host.List())
}

func TestLiveBuiltinResumeOpener(t *testing.T) {
	f := newBuiltinFixture(t)
	cwd := t.TempDir()
	f.writeTranscript(t, builtinTestSessionID, cwd)
	dbtest.SeedSession(t, f.db, builtinTestSessionID, "alpha")
	dbtest.SeedSession(t, f.db, "codex:other", "alpha", func(s *db.Session) { s.Agent = "codex" })
	path := "/api/v1/sessions/" + builtinTestSessionID + "/resume"

	status, data := f.do(t, http.MethodPost, path, map[string]any{"opener_id": "builtin", "skip_permissions": true})
	require.Equal(t, http.StatusOK, status, string(data))
	var resp resumeResponse
	require.NoError(t, json.Unmarshal(data, &resp))
	assert.True(t, resp.Launched)
	assert.NotEmpty(t, resp.TerminalID)
	assert.Equal(t, cwd, resp.Cwd)
	waitTerminalOutput(t, f.srv.builtin.host, resp.TerminalID,
		"ran: claude --resume "+builtinTestSessionID+" --dangerously-skip-permissions")

	// Resumed a moment ago: the UI shows that terminal instead.
	status, data = f.do(t, http.MethodPost, path, map[string]any{"opener_id": "builtin"})
	assert.Equal(t, http.StatusConflict, status, string(data))
	assert.Contains(t, string(data), "session_running")

	status, data = f.do(t, http.MethodPost, "/api/v1/sessions/codex:other/resume", map[string]any{"opener_id": "builtin"})
	assert.Equal(t, http.StatusBadRequest, status, string(data))
	assert.Len(t, f.srv.builtin.host.List(), 1)
}

func TestLiveBuiltinShutdownRecordsAndNextStartReopens(t *testing.T) {
	f := newBuiltinFixture(t)
	running := f.open(t, map[string]string{"command": "claude", "cwd": t.TempDir()})
	inBuiltin := liveTestSession(live.StatusWorking)
	inBuiltin.ID = builtinTestSessionID
	inBuiltin.Terminal = live.Terminal{App: live.TerminalAppBuiltin, TTY: running.TTY, ID: running.ID}
	elsewhere := liveTestSession(live.StatusWorking)
	f.src.set(inBuiltin, elsewhere)

	ctx, cancel := context.WithTimeout(t.Context(), socketHangGuard)
	defer cancel()
	require.NoError(t, f.srv.Shutdown(ctx))
	assert.Empty(t, f.srv.builtin.host.List())
	records := filepath.Join(f.dataDir, pty.RecordsFileName)
	info, err := os.Stat(records)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	// The next server resumes each recorded session once.
	next := newBuiltinFixture(t)
	recorded, err := os.ReadFile(records)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(next.dataDir, pty.RecordsFileName), recorded, 0o600))
	var resumed []string
	next.srv.builtin.resume = func(_ context.Context, id string, opts pty.ResumeOptions) (pty.Info, error) {
		assert.Equal(t, pty.ResumeOptions{}, opts)
		resumed = append(resumed, id)
		return pty.Info{}, nil
	}
	next.srv.ReopenBuiltinTerminals(t.Context())
	next.srv.ReopenBuiltinTerminals(t.Context())
	assert.Equal(t, []string{builtinTestSessionID}, resumed)
	assert.NoFileExists(t, filepath.Join(next.dataDir, pty.RecordsFileName))
}

func TestLiveBuiltinShutdownWithoutTerminalsKeepsNoRecord(t *testing.T) {
	f := newBuiltinFixture(t)
	f.src.set(liveTestSession(live.StatusWorking))
	require.NoError(t, f.srv.Shutdown(t.Context()))
	assert.NoFileExists(t, filepath.Join(f.dataDir, pty.RecordsFileName))
}

func TestIsLiveTerminalSocketPath(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{"/api/v1/live/terminals/abc/socket", true},
		{"/api/v1/live/terminals//socket", false},
		{"/api/v1/live/terminals/a/b/socket", false},
		{"/api/v1/live/terminals/abc", false},
		{"/api/v1/live/sessions/abc/socket", false},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			assert.Equal(t, tt.want, isLiveTerminalSocketPath(tt.path))
			assert.Equal(t, tt.want, isSSEPath(tt.path))
			assert.Equal(t, tt.want, isStreamingPath(tt.path))
		})
	}
}

func TestLiveNextActionTypesIntoABuiltinTerminal(t *testing.T) {
	f := newBuiltinFixture(t)
	info := f.open(t, map[string]string{"command": "claude", "cwd": t.TempDir()})
	waitTerminalOutput(t, f.srv.builtin.host, info.ID, "ran: claude")

	session := liveWorkSession()
	session.Terminal = live.Terminal{App: live.TerminalAppBuiltin, TTY: info.TTY, ID: info.ID}
	f.src.set(session)
	f.srv.liveTerminal = terminal.New(terminal.Config{
		Sessions: f.srv.live,
		Builtin:  f.srv.builtin.host,
		Run: func(_ context.Context, name string, _ ...string) ([]byte, error) {
			if filepath.Base(name) != "ps" {
				return nil, nil
			}
			return []byte(strings.TrimPrefix(info.TTY, "/dev/") + " claude\n"), nil
		},
	})

	status, data := f.do(t, http.MethodPost, nextActionPath(session.ID), map[string]string{"kind": "commit", "target": "/work/alpha"})
	require.Equal(t, http.StatusNoContent, status, string(data))
	waitTerminalOutput(t, f.srv.builtin.host, info.ID,
		"got: Commit your uncommitted changes in /work/alpha (branch dark-mode): theme.go, theme_test.go.")
}

// TestLiveControlRoutesRefuseCallersElsewhere: what starts a command or
// types into one answers 403 to any caller that is not straight from this
// machine, even with the server reachable by a LAN name.
func TestLiveControlRoutesRefuseCallersElsewhere(t *testing.T) {
	f := newBuiltinFixture(t, func(c *config.Config) { c.PublicURL = "http://agentsview.example:8080" })
	dbtest.SeedSession(t, f.db, builtinTestSessionID, "alpha")
	cwd := t.TempDir()
	f.writeTranscript(t, builtinTestSessionID, cwd)
	const session = "aaaaaaaa-0000-4000-8000-000000000001"
	routes := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"open a terminal", http.MethodPost, "/api/v1/live/terminals", `{"command":"claude","cwd":"` + cwd + `"}`},
		{"resume in a terminal", http.MethodPost, "/api/v1/live/terminals", `{"command":"resume","session_id":"` + builtinTestSessionID + `"}`},
		{"close a terminal", http.MethodDelete, "/api/v1/live/terminals/abc", ""},
		{"terminal socket", http.MethodGet, "/api/v1/live/terminals/abc/socket", ""},
		{"resume opener", http.MethodPost, "/api/v1/sessions/" + builtinTestSessionID + "/resume", `{"opener_id":"builtin","skip_permissions":true}`},
		{"focus", http.MethodPost, "/api/v1/live/sessions/" + session + "/focus", ""},
		{"raise", http.MethodPost, "/api/v1/live/sessions/" + session + "/raise", ""},
		{"text", http.MethodPost, "/api/v1/live/sessions/" + session + "/text", `{"text":"yes"}`},
		{"key", http.MethodPost, "/api/v1/live/sessions/" + session + "/key", `{"key":"return"}`},
		{"next action", http.MethodPost, nextActionPath(session), `{"kind":"commit","target":"/work/alpha"}`},
	}
	callers := []struct {
		name  string
		setup func(r *http.Request)
	}{
		{"another machine", func(r *http.Request) { r.RemoteAddr = "192.0.2.7:51000" }},
		{"through a proxy", func(r *http.Request) { r.Header.Set("X-Forwarded-For", "192.0.2.7") }},
		{"through a Forwarded proxy", func(r *http.Request) { r.Header.Set("Forwarded", "for=192.0.2.7") }},
		{"by the server's LAN name", func(r *http.Request) { r.Host = "agentsview.example:8080" }},
	}
	handler := f.srv.Handler()
	for _, route := range routes {
		for _, caller := range callers {
			t.Run(route.name+" from "+caller.name, func(t *testing.T) {
				req := httptest.NewRequestWithContext(t.Context(), route.method, route.path, strings.NewReader(route.body))
				req.RemoteAddr = "127.0.0.1:51000"
				req.Host = strings.TrimPrefix(f.url, "http://")
				req.Header.Set("Origin", f.origin)
				if route.body != "" {
					req.Header.Set("Content-Type", "application/json")
				}
				caller.setup(req)
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, req)
				assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
				assert.Contains(t, w.Body.String(), "only available to this machine")
			})
		}
	}
	assert.Empty(t, f.srv.builtin.host.List(), "no terminal was opened")

	// The same requests straight from this machine pass the gate: the
	// terminal opens, and the unknown terminal is not found.
	info := f.open(t, map[string]string{"command": "claude", "cwd": cwd})
	assert.Equal(t, cwd, info.Cwd)
	status, data := f.do(t, http.MethodDelete, "/api/v1/live/terminals/abc", nil)
	assert.Equal(t, http.StatusNotFound, status, string(data))
	localhost := httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/api/v1/live/terminals/abc", nil)
	localhost.RemoteAddr = "[::1]:51000"
	localhost.Host = "localhost:" + strconv.Itoa(f.srv.cfg.Port)
	localhost.Header.Set("Origin", f.origin)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, localhost)
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
}
