package server

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/coder/websocket"
	"github.com/danielgtaylor/huma/v2"

	"go.kenn.io/agentsview/internal/live/pty"
)

const (
	// liveSocketReadLimit bounds one client message: a large paste.
	liveSocketReadLimit = 1 << 20
	// liveSocketWriteTimeout bounds one message to a client that stopped
	// reading.
	liveSocketWriteTimeout = 10 * time.Second
	// liveSocketStatusBehind closes a socket whose client fell too far
	// behind the output; it attaches again from the offset it reached.
	liveSocketStatusBehind websocket.StatusCode = 4000
)

// liveTerminals is what the terminal socket needs of the built-in
// terminals; *pty.Host is one.
type liveTerminals interface {
	Attach(id string, from int64) (*pty.Attachment, error)
	Write(ctx context.Context, id string, data []byte) error
	Resize(id string, cols, rows int) error
}

// liveTerminalSocket serves one built-in terminal over a WebSocket, for
// GET /api/v1/live/terminals/{id}/socket?from=<offset>.
//
// The server sends, in order:
//  1. a text message {"type":"hello","terminal":<pty.Info>,"start":N}: the
//     terminal, ended or not, before any output, and the offset of the
//     first output byte that follows;
//  2. binary messages with the output from that offset on: the kept
//     output, then each new batch, contiguous;
//  3. {"type":"exit","exit_code":N} when the command exits while attached;
//  4. {"type":"closed"} when the terminal is closed or forgotten, then a
//     normal close.
//
// A client that falls too far behind is closed with status 4000; it
// attaches again with from set to the offset it reached (start plus the
// bytes it got). The client sends {"type":"input","data":"..."} or binary
// messages to type, and {"type":"resize","cols":N,"rows":N}.
type liveTerminalSocket struct {
	terminals liveTerminals
	// originAllowed checks the handshake's Origin: see
	// liveSocketOriginAllowed.
	originAllowed func(origin string) bool
	// available, when set, refuses the socket outside a local daemon.
	available func(ctx context.Context) error
}

type liveSocketHello struct {
	Type     string   `json:"type"`
	Terminal pty.Info `json:"terminal"`
	Start    int64    `json:"start"`
}

type liveSocketExit struct {
	Type     string `json:"type"`
	ExitCode int    `json:"exit_code"`
}

type liveSocketEvent struct {
	Type string `json:"type"`
}

type liveSocketClientMessage struct {
	Type string `json:"type"`
	Data string `json:"data"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

// liveSocketOriginAllowed reports whether a WebSocket handshake comes from
// one of the server's own origins. Browsers send Origin on every WebSocket
// handshake, and the CORS middleware lets GETs through from any origin, so
// without this a page elsewhere could type into a terminal. A handshake
// without an Origin is refused too: the app's UI is the only client. A
// handshake that carried the auth token skips this check, as it does CORS:
// a page elsewhere does not know the token.
func liveSocketOriginAllowed(
	origin string, allowed map[string]bool, bindAll bool, port int, allowedIPs map[string]bool,
) bool {
	if origin == "" {
		return false
	}
	if allowed[origin] {
		return true
	}
	return bindAll && isAllowedBindAllOrigin(origin, port, allowedIPs)
}

func (h *liveTerminalSocket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !isRemoteAuth(r) && !h.originAllowed(r.Header.Get("Origin")) {
		writeError(w, http.StatusForbidden, "origin not allowed")
		return
	}
	if h.available != nil {
		if err := h.available(r.Context()); err != nil {
			status := http.StatusInternalServerError
			if withStatus, ok := errors.AsType[huma.StatusError](err); ok {
				status = withStatus.GetStatus()
			}
			writeError(w, status, err.Error())
			return
		}
	}
	var from int64
	if raw := r.URL.Query().Get("from"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			writeError(w, http.StatusBadRequest, "from must be a non-negative offset")
			return
		}
		from = v
	}
	att, err := h.terminals.Attach(r.PathValue("id"), from)
	if errors.Is(err, pty.ErrNotFound) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "attach failed")
		return
	}
	defer att.Detach()

	// The Origin was checked above against the server's own origins; the
	// library's own check compares it with the Host header only, which a
	// reverse proxy or the desktop app may not match.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		// Accept answered the handshake with the error.
		return
	}
	defer func() { _ = conn.CloseNow() }()
	conn.SetReadLimit(liveSocketReadLimit)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go h.readInput(ctx, cancel, conn, att.Info.ID)
	h.stream(ctx, conn, att)
}

// stream sends the hello, the replay, and the events until the terminal
// closes, the client leaves or falls behind.
func (h *liveTerminalSocket) stream(ctx context.Context, conn *websocket.Conn, att *pty.Attachment) {
	if !writeSocketJSON(ctx, conn, liveSocketHello{Type: "hello", Terminal: att.Info, Start: att.Start}) {
		return
	}
	if len(att.Replay) > 0 && !writeSocket(ctx, conn, websocket.MessageBinary, att.Replay) {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-att.Events:
			if !ok {
				select {
				case <-att.Closed:
					// Closed while the client was behind: EventClosed did
					// not fit, the close still counts.
					if writeSocketJSON(ctx, conn, liveSocketEvent{Type: "closed"}) {
						_ = conn.Close(websocket.StatusNormalClosure, "terminal closed")
					}
				default:
					_ = conn.Close(liveSocketStatusBehind, "fell behind; attach again from the offset reached")
				}
				return
			}
			switch ev.Kind {
			case pty.EventOutput:
				if !writeSocket(ctx, conn, websocket.MessageBinary, ev.Output) {
					return
				}
			case pty.EventExit:
				if !writeSocketJSON(ctx, conn, liveSocketExit{Type: "exit", ExitCode: ev.ExitCode}) {
					return
				}
			case pty.EventClosed:
				if writeSocketJSON(ctx, conn, liveSocketEvent{Type: "closed"}) {
					_ = conn.Close(websocket.StatusNormalClosure, "terminal closed")
				}
				return
			}
		}
	}
}

// readInput passes the client's keys and sizes to the terminal until the
// client leaves. Input to an ended terminal is dropped.
func (h *liveTerminalSocket) readInput(ctx context.Context, done context.CancelFunc, conn *websocket.Conn, id string) {
	defer done()
	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		if typ == websocket.MessageBinary {
			_ = h.terminals.Write(ctx, id, data)
			continue
		}
		var msg liveSocketClientMessage
		if json.Unmarshal(data, &msg) != nil {
			continue
		}
		switch msg.Type {
		case "input":
			_ = h.terminals.Write(ctx, id, []byte(msg.Data))
		case "resize":
			// A size without both dimensions is malformed, not a request
			// for the smallest terminal.
			if msg.Cols > 0 && msg.Rows > 0 {
				_ = h.terminals.Resize(id, msg.Cols, msg.Rows)
			}
		}
	}
}

func writeSocket(ctx context.Context, conn *websocket.Conn, typ websocket.MessageType, data []byte) bool {
	ctx, cancel := context.WithTimeout(ctx, liveSocketWriteTimeout)
	defer cancel()
	return conn.Write(ctx, typ, data) == nil
}

func writeSocketJSON(ctx context.Context, conn *websocket.Conn, v any) bool {
	data, err := json.Marshal(v)
	if err != nil {
		return false
	}
	return writeSocket(ctx, conn, websocket.MessageText, data)
}
