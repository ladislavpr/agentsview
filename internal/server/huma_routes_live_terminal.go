package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"go.kenn.io/agentsview/internal/live"
	"go.kenn.io/agentsview/internal/live/terminal"
)

// registerLiveTerminalRoutes registers the routes that act on running
// sessions' terminals under the live group.
func (s *Server) registerLiveTerminalRoutes(group *huma.Group) {
	if s.liveTerminal == nil {
		s.liveTerminal = terminal.New(terminal.Config{Sessions: serverLiveSessions{s}, Builtin: s.builtin.host})
	}
	s.postLocal(group, "/sessions/{id}/focus", "Focus a running session's terminal", s.humaLiveFocus)
	s.postLocal(group, "/sessions/{id}/raise", "Raise a running session's terminal window", s.humaLiveRaise)
	s.postLocal(group, "/sessions/{id}/text", "Type a reply into a running session", s.humaLiveText)
	s.postLocal(group, "/sessions/{id}/key", "Press a key in a running session", s.humaLiveKey)
	s.postLocal(group, "/sessions/{id}/next-action", "Ask an idle session to take a next step of its work", s.humaLiveNextAction)
}

// serverLiveSessions reads the server's live monitor when asked, so the
// terminal controller follows the monitor the server holds.
type serverLiveSessions struct{ s *Server }

func (l serverLiveSessions) Snapshot(ctx context.Context) (live.Snapshot, error) {
	return l.s.live.Snapshot(ctx)
}

type liveSessionInput struct {
	ID string `path:"id" doc:"Live session ID"`
}

type liveTextRequest struct {
	Text string `json:"text" minLength:"1" doc:"Reply to type; Enter is pressed after it. No control characters except one trailing newline."`
}

type liveTextInput struct {
	ID   string `path:"id" doc:"Live session ID"`
	Body liveTextRequest
}

type liveKeyRequest struct {
	Key string `json:"key" pattern:"^(return|escape|up|down|tab|space|[A-Za-z0-9])$" doc:"A named key (return, escape, up, down, tab, space) or one letter or digit"`
}

type liveKeyInput struct {
	ID   string `path:"id" doc:"Live session ID"`
	Body liveKeyRequest
}

func (s *Server) humaLiveFocus(ctx context.Context, in *liveSessionInput) (*jsonOutput[liveFocusResponse], error) {
	return s.liveFocusAction(ctx, "focus", func() (terminal.Focused, error) { return s.liveTerminal.Focus(ctx, in.ID) })
}

func (s *Server) humaLiveRaise(ctx context.Context, in *liveSessionInput) (*jsonOutput[liveFocusResponse], error) {
	return s.liveFocusAction(ctx, "raise", func() (terminal.Focused, error) { return s.liveTerminal.Raise(ctx, in.ID) })
}

// liveFocusAction runs focus or raise and names the built-in terminal the
// UI shows when the session runs in one.
func (s *Server) liveFocusAction(
	ctx context.Context, name string, op func() (terminal.Focused, error),
) (*jsonOutput[liveFocusResponse], error) {
	var focused terminal.Focused
	err := s.liveTerminalAction(ctx, name, func() error {
		var err error
		focused, err = op()
		return err
	})
	if err != nil {
		return nil, err
	}
	return &jsonOutput[liveFocusResponse]{Body: liveFocusResponse{BuiltinTerminal: focused.BuiltinTerminal}}, nil
}

func (s *Server) humaLiveText(ctx context.Context, in *liveTextInput) (*noContentOutput, error) {
	err := s.liveTerminalAction(ctx, "text", func() error { return s.liveTerminal.SendText(ctx, in.ID, in.Body.Text) })
	if err != nil {
		return nil, err
	}
	return &noContentOutput{Status: http.StatusNoContent}, nil
}

func (s *Server) humaLiveKey(ctx context.Context, in *liveKeyInput) (*noContentOutput, error) {
	err := s.liveTerminalAction(ctx, "key", func() error { return s.liveTerminal.SendKey(ctx, in.ID, in.Body.Key) })
	if err != nil {
		return nil, err
	}
	return &noContentOutput{Status: http.StatusNoContent}, nil
}

// liveTerminalAction runs a terminal operation on this host's sessions and
// maps its errors to statuses: 400 for bad input, 404 for an unknown
// session, 409 for one that cannot take it (ended, no known terminal, or a
// terminal this platform cannot drive).
func (s *Server) liveTerminalAction(ctx context.Context, name string, op func() error) error {
	if err := s.requireLiveSessions(ctx); err != nil {
		return err
	}
	return liveTerminalError(name, op())
}

// liveTerminalError maps a terminal operation's error to its status, as
// liveTerminalAction describes.
func liveTerminalError(name string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, terminal.ErrInvalidKey), errors.Is(err, terminal.ErrInvalidText):
		return apiError(http.StatusBadRequest, err.Error())
	case errors.Is(err, terminal.ErrNotFound):
		return apiError(http.StatusNotFound, err.Error())
	case errors.Is(err, terminal.ErrEnded), errors.Is(err, terminal.ErrNoTerminal), errors.Is(err, terminal.ErrUnsupported):
		return apiError(http.StatusConflict, err.Error())
	default:
		return internalError("live session "+name, err)
	}
}
