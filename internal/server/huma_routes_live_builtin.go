package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/live"
	"go.kenn.io/agentsview/internal/live/pty"
	"go.kenn.io/agentsview/internal/parser"
)

// builtinOpenerID is the resume opener that resumes a Claude Code session
// in a built-in terminal.
const builtinOpenerID = "builtin"

// builtinShutdownGrace is how long the built-in terminals get to end at
// shutdown, alongside the HTTP server's, before what ignores the hangup is
// killed.
const builtinShutdownGrace = 2 * time.Second

// liveBuiltin holds the built-in terminals the server runs.
type liveBuiltin struct {
	host     *pty.Host
	launcher *pty.Launcher
	// source scans the running sessions; the live monitor reads it through
	// recorded.
	source live.Source
	// records keeps the sessions to resume at the next start; nil without
	// a data dir, when nothing is kept.
	records *pty.Records
	// resume reopens a recorded session; the launcher's Resume.
	resume func(ctx context.Context, sessionID string, opts pty.ResumeOptions) (pty.Launch, error)
}

// newLiveBuiltin creates the built-in terminal host from cfg. A terminal
// that runs holds off the idle exit.
func (s *Server) newLiveBuiltin(claudeDir string, cfg pty.Config) *liveBuiltin {
	b := &liveBuiltin{}
	if s.dataDir != "" {
		records, err := pty.LoadRecords(filepath.Join(s.dataDir, pty.RecordsFileName))
		if err != nil {
			log.Printf("built-in terminals: %v", err)
		}
		b.records = records
	}
	cfg.BeginWork = s.idle.BeginWork
	cfg.Ended = func(id string) {
		b.records.Ended(id)
		b.launcher.Ended(id)
	}
	b.host = pty.New(cfg)
	b.launcher = pty.NewLauncher(pty.LauncherConfig{
		Host:      b.host,
		ClaudeDir: claudeDir,
		Binary:    s.cfg.Agent[string(parser.AgentClaude)].Binary,
		Sessions:  serverLiveSessions{s},
		Records:   b.records,
	})
	b.source = live.NewDefaultSource(claudeDir, b.host, s.liveOwnProcesses())
	b.resume = b.launcher.Resume
	return b
}

// recorded is src, whose scans keep the record of the sessions in built-in
// terminals current: a session started there, or one that changed its ID,
// is recorded once a scan finds it.
func (b *liveBuiltin) recorded(src live.Source) live.Source {
	return recordingSource{Source: src, records: b.records}
}

type recordingSource struct {
	live.Source
	records *pty.Records
}

func (r recordingSource) Scan(ctx context.Context) (live.Snapshot, error) {
	snap, err := r.Source.Scan(ctx)
	if err != nil {
		return snap, err
	}
	for _, s := range snap.Sessions {
		if s.Terminal.App == live.TerminalAppBuiltin && s.Terminal.ID != "" {
			r.records.Track(s.Terminal.ID, s.ID)
		}
	}
	return snap, nil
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
	if err := s.requireLiveControl(ctx); err != nil {
		return nil, err
	}
	var (
		launch pty.Launch
		err    error
	)
	switch in.Body.Command {
	case "claude":
		if in.Body.Cwd == "" {
			return nil, apiError(http.StatusBadRequest, "cwd is required to start a session")
		}
		launch, err = s.builtin.launcher.Start(ctx, in.Body.Cwd)
		if errors.Is(err, pty.ErrFolderNotPlain) {
			return nil, apiError(http.StatusBadRequest, pty.ErrBadFolder.Error())
		}
	case "resume":
		launch, err = s.builtin.launcher.Resume(ctx, in.Body.SessionID, pty.ResumeOptions{})
	default:
		return nil, apiError(http.StatusBadRequest, "command must be claude or resume")
	}
	if err != nil {
		return nil, liveBuiltinError("open terminal", err)
	}
	return &createdOutput[pty.Info]{Status: http.StatusCreated, Body: launch.Info}, nil
}

func (s *Server) humaCloseLiveTerminal(ctx context.Context, in *liveTerminalInput) (*noContentOutput, error) {
	if err := s.requireLiveControl(ctx); err != nil {
		return nil, err
	}
	if !s.builtin.host.Close(in.ID) {
		return nil, apiError(http.StatusNotFound, pty.ErrNotFound.Error())
	}
	return &noContentOutput{Status: http.StatusNoContent}, nil
}

// humaResumeBuiltin is the builtin resume opener: it resumes a Claude Code
// session in a built-in terminal, in the folder its transcript belongs to.
// The response shows the command the terminal runs and where, not the one
// the other openers would have run.
func (s *Server) humaResumeBuiltin(
	ctx context.Context, session *db.Session, rawID, _ string, req resumeRequest,
) (*jsonOutput[resumeResponse], error) {
	if session.Agent != "claude" {
		return nil, apiError(http.StatusBadRequest, "built-in terminals only resume Claude sessions")
	}
	if err := s.requireLiveControl(ctx); err != nil {
		return nil, err
	}
	launch, err := s.builtin.launcher.Resume(ctx, rawID, pty.ResumeOptions{
		SkipPermissions: req.SkipPermissions,
		ForkSession:     req.ForkSession,
	})
	if err != nil {
		return nil, liveBuiltinError("resume", err)
	}
	return &jsonOutput[resumeResponse]{Body: resumeResponse{
		Launched:   true,
		Terminal:   "Built-in terminal",
		TerminalID: launch.ID,
		Command:    commandWithDir(launch.Command, launch.Cwd),
		Cwd:        launch.Cwd,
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

// shutdownBuiltinTerminals closes every built-in terminal. The record of
// their sessions is current already, and stays for the next start. The
// terminals get builtinShutdownGrace of ctx; what ignores the hangup is
// killed then.
func (s *Server) shutdownBuiltinTerminals(ctx context.Context) error {
	b := s.builtin
	if b == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, builtinShutdownGrace)
	defer cancel()
	if err := b.host.Shutdown(ctx); err != nil {
		return fmt.Errorf("built-in terminals: %w", err)
	}
	return nil
}

// resumeFailedForGood reports whether a recorded session's resume failed
// for a reason the next start would meet again; it is not kept.
func resumeFailedForGood(err error) bool {
	for _, target := range []error{
		pty.ErrInvalidSessionID, pty.ErrRunning, pty.ErrNoTranscript, pty.ErrUnknownFolder,
		pty.ErrFolderNotPlain, pty.ErrFolderGone, pty.ErrUnsupported,
	} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

// ReopenBuiltinTerminals resumes, each once, the Claude Code sessions that
// ran in built-in terminals when the server last stopped, with the flags
// they ran with. A session whose resume failed for a passing reason (the
// server stopping, a scan or a pty that failed) stays for the next start.
// Call it once, when a real daemon has started listening.
func (s *Server) ReopenBuiltinTerminals(ctx context.Context) {
	b := s.builtin
	if b == nil || s.requireLiveSessions(ctx) != nil {
		return
	}
	records := b.records.Take()
	if len(records) == 0 {
		return
	}
	reopened, kept := 0, 0
	for _, rec := range records {
		_, err := b.resume(ctx, rec.SessionID, pty.ResumeOptions{SkipPermissions: rec.SkipPermissions})
		switch {
		case err == nil:
			reopened++
		case resumeFailedForGood(err):
			log.Printf("built-in terminals: resume a recorded session: %v", err)
		default:
			log.Printf("built-in terminals: resume a recorded session, kept for the next start: %v", err)
			kept++
			continue
		}
		b.records.Settle(rec.SessionID)
	}
	log.Printf("built-in terminals: reopened %d of %d recorded sessions, %d kept", reopened, len(records), kept)
}

// holdResume answers 409 session_running, as a built-in resume does, when
// a terminal is asked to resume a local Claude session that runs or was
// resumed moments ago: two claudes would write one transcript. Otherwise
// it holds the session (pty.Launcher.Hold) and returns the release, for a
// resume that did not launch. A fork starts a new session, and a session
// ID the launcher does not take is left to the resume as before: neither
// is held.
func (s *Server) holdResume(
	ctx context.Context, session *db.Session, host, rawID string, req resumeRequest,
) (release func(), err error) {
	none := func() {}
	if s.builtin == nil || session.Agent != "claude" || host != "" || req.ForkSession {
		return none, nil
	}
	release, err = s.builtin.launcher.Hold(ctx, rawID)
	switch {
	case errors.Is(err, pty.ErrRunning):
		return nil, liveBuiltinError("resume", err)
	case err != nil:
		return none, nil
	}
	return release, nil
}
