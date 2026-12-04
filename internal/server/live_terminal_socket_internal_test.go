//go:build !windows

package server

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/live/pty"
)

// socketHangGuard bounds a wait for a real terminal; it only fails a test
// that would otherwise hang.
const socketHangGuard = 10 * time.Second

const socketTestOrigin = "http://127.0.0.1:8080"

// newSocketFixture serves the terminal socket of a real terminal host that
// runs /bin/sh with a scratch HOME.
func newSocketFixture(t *testing.T, available func(context.Context) error) (*pty.Host, string) {
	t.Helper()
	host := pty.New(pty.Config{Shell: "/bin/sh", Env: []string{"PATH=/usr/bin:/bin", "HOME=" + t.TempDir()}})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), socketHangGuard)
		defer cancel()
		assert.NoError(t, host.Shutdown(ctx))
	})
	mux := http.NewServeMux()
	mux.Handle("GET /api/v1/live/terminals/{id}/socket", &liveTerminalSocket{
		terminals:     host,
		originAllowed: func(origin string) bool { return origin == socketTestOrigin },
		available:     available,
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return host, "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/v1/live/terminals/"
}

func openSocketTerminal(t *testing.T, host *pty.Host, command string) pty.Info {
	t.Helper()
	info, err := host.Open(t.Context(), pty.OpenRequest{Command: command, Cwd: t.TempDir()})
	require.NoError(t, err)
	return info
}

func dialSocket(t *testing.T, ctx context.Context, url string) *websocket.Conn {
	t.Helper()
	conn, resp, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": {socketTestOrigin}},
	})
	require.NoError(t, err)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

// socketReader reads a socket's messages: text ones decoded, binary ones
// appended to the output.
type socketReader struct {
	t      *testing.T
	ctx    context.Context
	conn   *websocket.Conn
	output strings.Builder
}

// next decodes the next text message into v, gathering output on the way.
func (r *socketReader) next(v any) {
	r.t.Helper()
	for {
		typ, data, err := r.conn.Read(r.ctx)
		require.NoError(r.t, err)
		if typ == websocket.MessageBinary {
			r.output.Write(data)
			continue
		}
		require.NoError(r.t, json.Unmarshal(data, v))
		return
	}
}

// waitOutput reads until the output contains want.
func (r *socketReader) waitOutput(want string) {
	r.t.Helper()
	for !strings.Contains(r.output.String(), want) {
		typ, data, err := r.conn.Read(r.ctx)
		require.NoError(r.t, err, "output so far: %q", r.output.String())
		if typ == websocket.MessageBinary {
			r.output.Write(data)
		}
	}
}

func sendSocketJSON(t *testing.T, ctx context.Context, conn *websocket.Conn, v any) {
	t.Helper()
	data, err := json.Marshal(v)
	require.NoError(t, err)
	require.NoError(t, conn.Write(ctx, websocket.MessageText, data))
}

func TestLiveTerminalSocketStreamsAndTakesInput(t *testing.T) {
	host, base := newSocketFixture(t, nil)
	info := openSocketTerminal(t, host, `printf 'ready\n'; read line; stty size; printf 'got:%s\n' "$line"; read rest; exit 4`)
	ctx, cancel := context.WithTimeout(t.Context(), socketHangGuard)
	defer cancel()
	conn := dialSocket(t, ctx, base+info.ID+"/socket")
	r := &socketReader{t: t, ctx: ctx, conn: conn}

	var hello liveSocketHello
	r.next(&hello)
	assert.Equal(t, "hello", hello.Type)
	assert.Equal(t, int64(0), hello.Start)
	assert.Equal(t, info.ID, hello.Terminal.ID)
	assert.False(t, hello.Terminal.Exited)

	r.waitOutput("ready")
	sendSocketJSON(t, ctx, conn, liveSocketClientMessage{Type: "resize", Cols: 90, Rows: 30})
	sendSocketJSON(t, ctx, conn, liveSocketClientMessage{Type: "input", Data: "hello\r"})
	r.waitOutput("got:hello")
	assert.Contains(t, r.output.String(), "30 90")
	require.NoError(t, conn.Write(ctx, websocket.MessageBinary, []byte("bye\r")))

	var exit liveSocketExit
	r.next(&exit)
	assert.Equal(t, liveSocketExit{Type: "exit", ExitCode: 4}, exit)
}

func TestLiveTerminalSocketReplaysAnEndedTerminalFromAnOffset(t *testing.T) {
	host, base := newSocketFixture(t, nil)
	info := openSocketTerminal(t, host, `printf 'abcdef'`)
	att, err := host.Attach(info.ID, 0)
	require.NoError(t, err)
	for ev := range att.Events {
		if ev.Kind == pty.EventExit {
			break
		}
	}
	att.Detach()

	ctx, cancel := context.WithTimeout(t.Context(), socketHangGuard)
	defer cancel()
	ended, ok := host.Get(info.ID)
	require.True(t, ok)
	from := ended.End - 3
	conn := dialSocket(t, ctx, base+info.ID+"/socket?from="+strconv.FormatInt(from, 10))
	r := &socketReader{t: t, ctx: ctx, conn: conn}

	var hello liveSocketHello
	r.next(&hello)
	assert.Empty(t, r.output.String(), "the hello comes before the output")
	assert.True(t, hello.Terminal.Exited, "an ended terminal says so before its output")
	assert.Equal(t, from, hello.Start)
	r.waitOutput("def")
	assert.Equal(t, "def", r.output.String())

	require.True(t, host.Close(info.ID))
	var closed liveSocketEvent
	r.next(&closed)
	assert.Equal(t, "closed", closed.Type)
	_, _, err = conn.Read(ctx)
	assert.Equal(t, websocket.StatusNormalClosure, websocket.CloseStatus(err))
}

func TestLiveTerminalSocketRefuses(t *testing.T) {
	host, base := newSocketFixture(t, func(context.Context) error { return nil })
	info := openSocketTerminal(t, host, `sleep 30`)

	tests := []struct {
		name   string
		path   string
		origin string
		want   int
	}{
		{"another origin", info.ID + "/socket", "http://evil.example", http.StatusForbidden},
		{"no origin", info.ID + "/socket", "", http.StatusForbidden},
		{"unknown terminal", "nope/socket", socketTestOrigin, http.StatusNotFound},
		{"bad offset", info.ID + "/socket?from=-1", socketTestOrigin, http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			header := http.Header{}
			if tt.origin != "" {
				header.Set("Origin", tt.origin)
			}
			_, resp, err := websocket.Dial(t.Context(), base+tt.path, &websocket.DialOptions{HTTPHeader: header})
			require.Error(t, err)
			require.NotNil(t, resp)
			_ = resp.Body.Close()
			assert.Equal(t, tt.want, resp.StatusCode)
		})
	}
}

func TestLiveTerminalSocketOutsideALocalDaemon(t *testing.T) {
	unavailable := func(context.Context) error {
		return apiError(http.StatusServiceUnavailable, "live sessions are only available from a local daemon")
	}
	_, base := newSocketFixture(t, unavailable)
	_, resp, err := websocket.Dial(t.Context(), base+"any/socket", &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": {socketTestOrigin}},
	})
	require.Error(t, err)
	require.NotNil(t, resp)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
}

func TestLiveSocketOriginAllowed(t *testing.T) {
	allowed := map[string]bool{"http://127.0.0.1:8080": true}
	ips := map[string]bool{"192.168.1.5": true}
	tests := []struct {
		name    string
		origin  string
		bindAll bool
		want    bool
	}{
		{"the server's origin", "http://127.0.0.1:8080", false, true},
		{"empty", "", false, false},
		{"another site", "https://evil.example", false, false},
		{"another port", "http://127.0.0.1:9999", false, false},
		{"a LAN address when bound to all interfaces", "http://192.168.1.5:8080", true, true},
		{"a LAN address otherwise", "http://192.168.1.5:8080", false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, liveSocketOriginAllowed(tt.origin, allowed, tt.bindAll, 8080, ips))
		})
	}
}

func TestLiveTerminalSocketIgnoresAMalformedResize(t *testing.T) {
	host, base := newSocketFixture(t, nil)
	info := openSocketTerminal(t, host, `printf 'ready\n'; read a; stty size; read b; stty size; printf 'done\n'; read c`)
	ctx, cancel := context.WithTimeout(t.Context(), socketHangGuard)
	defer cancel()
	conn := dialSocket(t, ctx, base+info.ID+"/socket")
	r := &socketReader{t: t, ctx: ctx, conn: conn}
	var hello liveSocketHello
	r.next(&hello)
	r.waitOutput("ready")

	sendSocketJSON(t, ctx, conn, liveSocketClientMessage{Type: "resize", Cols: 90, Rows: 30})
	sendSocketJSON(t, ctx, conn, liveSocketClientMessage{Type: "input", Data: "\r"})
	r.waitOutput("30 90")
	sendSocketJSON(t, ctx, conn, liveSocketClientMessage{Type: "resize", Cols: 100})
	require.NoError(t, conn.Write(ctx, websocket.MessageText, []byte(`{"type":"resize"}`)))
	sendSocketJSON(t, ctx, conn, liveSocketClientMessage{Type: "input", Data: "\r"})
	r.waitOutput("done")
	assert.Equal(t, 2, strings.Count(r.output.String(), "30 90"), "the size stays: %q", r.output.String())
}

// TestLiveTerminalSocketTellsACloseFromFallingBehind: an attachment whose
// events ended reports the close when the terminal was closed, even when
// EventClosed did not fit, and asks for a new attach otherwise.
func TestLiveTerminalSocketTellsACloseFromFallingBehind(t *testing.T) {
	tests := []struct {
		name       string
		closed     bool
		wantStatus websocket.StatusCode
	}{
		{name: "closed while behind", closed: true, wantStatus: websocket.StatusNormalClosure},
		{name: "fell behind", closed: false, wantStatus: liveSocketStatusBehind},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			events := make(chan pty.Event)
			close(events)
			closed := make(chan struct{})
			if tt.closed {
				close(closed)
			}
			att := &pty.Attachment{Info: pty.Info{ID: "t1"}, Events: events, Closed: closed}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer func() { _ = conn.CloseNow() }()
				(&liveTerminalSocket{}).stream(r.Context(), conn, att)
			}))
			t.Cleanup(srv.Close)
			ctx, cancel := context.WithTimeout(t.Context(), socketHangGuard)
			defer cancel()
			conn, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
			require.NoError(t, err)
			if resp.Body != nil {
				_ = resp.Body.Close()
			}
			t.Cleanup(func() { _ = conn.CloseNow() })
			r := &socketReader{t: t, ctx: ctx, conn: conn}
			var hello liveSocketHello
			r.next(&hello)
			assert.Equal(t, "t1", hello.Terminal.ID)
			if tt.closed {
				var ev liveSocketEvent
				r.next(&ev)
				assert.Equal(t, "closed", ev.Type)
			}
			_, _, err = conn.Read(ctx)
			assert.Equal(t, tt.wantStatus, websocket.CloseStatus(err))
		})
	}
}
