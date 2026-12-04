package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/live"
	"go.kenn.io/agentsview/internal/live/pty"
)

// builtinOpenerID is the resume opener that resumes a Claude Code session
// in a built-in terminal.
const builtinOpenerID = "builtin"

// liveBuiltin holds the built-in terminals the server runs.
type liveBuiltin struct {
	host     *pty.Host
	launcher *pty.Launcher
	// source scans the running sessions at shutdown, when the live
	// monitor's lifetime has already ended.
	source live.Source
	// records is the file that keeps the sessions to resume at the next
	// start; empty without a data dir, when nothing is kept.
	records string
	// resume reopens a recorded session; the launcher's Resume.
	resume func(ctx context.Context, sessionID string, opts pty.ResumeOptions) (pty.Info, error)
}

// newLiveBuiltin creates the built-in terminal host from cfg. A terminal
// that runs holds off the idle exit.
func (s *Server) newLiveBuiltin(claudeDir string, cfg pty.Config) *liveBuiltin {
	cfg.BeginWork = s.idle.BeginWork
	host := pty.New(cfg)
	b := &liveBuiltin{
		host:     host,
		launcher: pty.NewLauncher(host, claudeDir, serverLiveSessions{s}),
		source:   live.NewDefaultSource(claudeDir, host, s.liveOwnProcesses()),
	}
	b.resume = b.launcher.Resume
	if s.dataDir != "" {
		b.records = filepath.Join(s.dataDir, pty.RecordsFileName)
	}
	return b
}

const liveTerminalSocketPath = "/api/v1/live/terminals/{id}/socket"

// isLiveTerminalSocketPath reports whether path is a built-in terminal's
// WebSocket, which takes the auth token as a query parameter (browsers
// cannot set headers on a WebSocket) and is never compressed.
func isLiveTerminalSocketPath(path string) bool {
	rest, ok := strings.CutPrefix(path, "/api/v1/live/terminals/")
	if !ok {
		return false
	}
	id, ok := strings.CutSuffix(rest, "/socket")
	return ok && id != "" && !strings.Contains(id, "/")
}

// registerLiveBuiltinRoutes registers the built-in terminal routes under
// the live group, and the terminal socket. The socket is left out of the
// OpenAPI contract: a WebSocket is no request a generated client can make,
// so its protocol is documented on liveTerminalSocket.
func (s *Server) registerLiveBuiltinRoutes(group *huma.Group) {
	s.get(group, "/terminals", "List built-in terminals", s.humaLiveTerminals)
	s.postLocal(group, "/terminals", "Open a built-in terminal running Claude Code", s.humaOpenLiveTerminal)
	s.deleteLocal(group, "/terminals/{id}", "Close a built-in terminal", s.humaCloseLiveTerminal)

	allowedOrigins := buildAllowedOrigins(s.cfg.Host, s.cfg.Port, s.cfg.PublicOrigins)
	bindAll := isBindAll(s.cfg.Host)
	var bindAllIPs map[string]bool
	if bindAll {
		bindAllIPs = localInterfaceIPs()
	}
	socket := &liveTerminalSocket{
		terminals: s.builtin.host,
		originAllowed: func(origin string) bool {
			return liveSocketOriginAllowed(origin, allowedOrigins, bindAll, s.cfg.Port, bindAllIPs)
		},
		available: s.requireLiveControl,
	}
	s.handleHTTP(&huma.Operation{Method: http.MethodGet, Path: liveTerminalSocketPath, Hidden: true}, socket.ServeHTTP)
}

type liveTerminalsResponse struct {
	Terminals []pty.Info `json:"terminals" doc:"Built-in terminals, running or recently ended, oldest first"`
}

type liveOpenTerminalRequest struct {
	Command   string `json:"command" enum:"claude,resume" doc:"claude starts a new session in cwd; resume resumes session_id in the folder its transcript belongs to"`
	Cwd       string `json:"cwd,omitempty" doc:"Absolute path of the folder to start a new session in (command claude)"`
	SessionID string `json:"session_id,omitempty" doc:"Claude Code session ID to resume (command resume)"`
}

type liveOpenTerminalInput struct {
	Body liveOpenTerminalRequest
}

type liveTerminalInput struct {
	ID string `path:"id" doc:"Built-in terminal ID"`
}

// liveFocusResponse tells the UI where a session's terminal is shown.
type liveFocusResponse struct {
	BuiltinTerminal string `json:"builtin_terminal,omitempty" doc:"Built-in terminal ID when the session runs in one: the UI shows that terminal, as no window was raised"`
}

func (s *Server) humaLiveTerminals(ctx context.Context, _ *emptyInput) (*jsonOutput[liveTerminalsResponse], error) {
	if err := s.requireLiveSessions(ctx); err != nil {
		return nil, err
	}
	return &jsonOutput[liveTerminalsResponse]{Body: liveTerminalsResponse{Terminals: s.builtin.host.List()}}, nil
}

// humaOpenLiveTerminal builds the command itself: the client names a
// folder or a session ID, never a command.
func (s *Server) humaOpenLiveTerminal(
	ctx context.Context, in *liveOpenTerminalInput,
) (*createdOutput[pty.Info], error) {
	if err := s.requireLiveSessions(ctx); err != nil {
		return nil, err
	}
	var (
		info pty.Info
		err  error
	)
	switch in.Body.Command {
	case "claude":
		if in.Body.Cwd == "" {
			return nil, apiError(http.StatusBadRequest, "cwd is required to start a session")
		}
		info, err = s.builtin.launcher.Start(ctx, in.Body.Cwd)
		if errors.Is(err, pty.ErrFolderNotPlain) {
			return nil, apiError(http.StatusBadRequest, pty.ErrBadFolder.Error())
		}
	case "resume":
		info, err = s.builtin.launcher.Resume(ctx, in.Body.SessionID, pty.ResumeOptions{})
	default:
		return nil, apiError(http.StatusBadRequest, "command must be claude or resume")
	}
	if err != nil {
		return nil, liveBuiltinError("open terminal", err)
	}
	return &createdOutput[pty.Info]{Status: http.StatusCreated, Body: info}, nil
}

func (s *Server) humaCloseLiveTerminal(ctx context.Context, in *liveTerminalInput) (*noContentOutput, error) {
	if err := s.requireLiveSessions(ctx); err != nil {
		return nil, err
	}
	if !s.builtin.host.Close(in.ID) {
		return nil, apiError(http.StatusNotFound, pty.ErrNotFound.Error())
	}
	return &noContentOutput{Status: http.StatusNoContent}, nil
}

// humaResumeBuiltin is the builtin resume opener: it resumes a Claude Code
// session in a built-in terminal, in the folder its transcript belongs to.
func (s *Server) humaResumeBuiltin(
	ctx context.Context, session *db.Session, rawID, responseCmd string, req resumeRequest,
) (*jsonOutput[resumeResponse], error) {
	if session.Agent != "claude" {
		return nil, apiError(http.StatusBadRequest, "built-in terminals only resume Claude sessions")
	}
	if err := s.requireLiveControl(ctx); err != nil {
		return nil, err
	}
	info, err := s.builtin.launcher.Resume(ctx, rawID, pty.ResumeOptions{
		SkipPermissions: req.SkipPermissions,
		ForkSession:     req.ForkSession,
	})
	if err != nil {
		return nil, liveBuiltinError("resume", err)
	}
	return &jsonOutput[resumeResponse]{Body: resumeResponse{
		Launched:   true,
		Terminal:   "Built-in terminal",
		TerminalID: info.ID,
		Command:    responseCmd,
		Cwd:        info.Cwd,
	}}, nil
}

// liveBuiltinError maps the launcher's and host's errors to statuses. A
// session that runs already answers 409 with code session_running: the UI
// shows its terminal instead.
func liveBuiltinError(name string, err error) error {
	switch {
	case errors.Is(err, pty.ErrInvalidSessionID), errors.Is(err, pty.ErrBadFolder):
		return apiError(http.StatusBadRequest, err.Error())
	case errors.Is(err, pty.ErrNoTranscript):
		return apiError(http.StatusNotFound, err.Error())
	case errors.Is(err, pty.ErrRunning):
		return apiErrorWithCode(http.StatusConflict, "session_running", err.Error())
	case errors.Is(err, pty.ErrUnknownFolder), errors.Is(err, pty.ErrFolderNotPlain), errors.Is(err, pty.ErrFolderGone):
		return apiError(http.StatusConflict, err.Error())
	case errors.Is(err, pty.ErrUnsupported):
		return apiError(http.StatusNotImplemented, err.Error())
	case errors.Is(err, pty.ErrShuttingDown):
		return apiError(http.StatusServiceUnavailable, err.Error())
	default:
		return internalError("built-in terminal "+name, err)
	}
}

// shutdownBuiltinTerminals records the Claude Code sessions still running
// in built-in terminals, to resume them at the next start, then closes
// every terminal. It scans with the shutdown's ctx: the live monitor's
// lifetime has ended by now.
func (s *Server) shutdownBuiltinTerminals(ctx context.Context) error {
	b := s.builtin
	if b == nil {
		return nil
	}
	if b.records != "" && anyRunning(b.host.List()) {
		snap, err := b.source.Scan(ctx)
		if err != nil {
			log.Printf("built-in terminals: scan at shutdown: %v", err)
		} else if plan := pty.PlanQuit(snap, b.host.IsRunning); len(plan.Sessions) > 0 {
			if err := pty.SaveRecords(b.records, plan.Sessions); err != nil {
				log.Printf("built-in terminals: %v", err)
			} else {
				log.Printf("built-in terminals: recorded %d sessions to resume at the next start", len(plan.Sessions))
			}
		}
	}
	return b.host.Shutdown(ctx)
}

func anyRunning(terminals []pty.Info) bool {
	for _, t := range terminals {
		if !t.Exited {
			return true
		}
	}
	return false
}

// ReopenBuiltinTerminals resumes, each once, the Claude Code sessions that
// ran in built-in terminals when the server last stopped, and deletes
// their record. Call it once, when a real daemon has started listening.
func (s *Server) ReopenBuiltinTerminals(ctx context.Context) {
	b := s.builtin
	if b == nil || b.records == "" || s.requireLiveSessions(ctx) != nil {
		return
	}
	ids, err := pty.TakeRecords(b.records)
	if err != nil {
		log.Printf("built-in terminals: %v", err)
	}
	if len(ids) == 0 {
		return
	}
	reopened := 0
	for _, id := range ids {
		if _, err := b.resume(ctx, id, pty.ResumeOptions{}); err != nil {
			log.Printf("built-in terminals: resume a recorded session: %v", err)
			continue
		}
		reopened++
	}
	log.Printf("built-in terminals: reopened %d of %d recorded sessions", reopened, len(ids))
}
