package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/danielgtaylor/huma/v2"

	"go.kenn.io/agentsview/internal/live/approval"
	"go.kenn.io/agentsview/internal/live/livecfg"
	"go.kenn.io/agentsview/internal/live/pty"
	"go.kenn.io/agentsview/internal/live/terminal"
	"go.kenn.io/agentsview/internal/sessionwatch"
	"go.kenn.io/agentsview/internal/stringutil"
)

// liveAgent holds what agents (the MCP server's live tools) ask of the
// user: the questions waiting in the app, and the pace of their resumes.
type liveAgent struct {
	approvals *approval.Broker
	gate      *approval.Gate
}

func newLiveAgent() *liveAgent {
	return &liveAgent{approvals: approval.NewBroker(), gate: approval.NewGate()}
}

// maxApprovalTitleRunes bounds the session title a question shows.
const maxApprovalTitleRunes = 120

// registerLiveAgentRoutes registers the routes agents resume sessions
// through, and those the app answers their questions with. All of them
// are for callers on this machine only.
func (s *Server) registerLiveAgentRoutes(group *huma.Group) {
	local, timeout := s.liveLocalOnly, s.humaTimeout()
	registerRoute(group, http.MethodGet, "/approvals", "List agent requests waiting for the user's answer", s.humaLiveApprovals, timeout, local)
	s.stream(group, http.MethodGet, "/approvals/events", "Watch agent requests waiting for the user's answer", s.humaLiveApprovalEvents, local)
	s.postLocal(group, "/approvals/{id}", "Answer an agent's request", s.humaAnswerLiveApproval)
	// No route timeout: the request waits for the user's answer.
	registerRoute(group, http.MethodPost, "/agent/resume", "Resume a past session for an agent, once the user allows it", s.humaLiveAgentResume, local,
		func(op *huma.Operation) { op.Errors = append(op.Errors, http.StatusTooManyRequests) })
}

type liveApprovalsResponse struct {
	Approvals []approval.Pending `json:"approvals" doc:"Agent requests waiting for the user's answer, oldest first; at most one waits at a time"`
}

func (s *Server) humaLiveApprovals(ctx context.Context, _ *emptyInput) (*jsonOutput[liveApprovalsResponse], error) {
	if err := s.requireLiveSessions(ctx); err != nil {
		return nil, err
	}
	return &jsonOutput[liveApprovalsResponse]{Body: liveApprovalsResponse{Approvals: s.liveAgent.approvals.List()}}, nil
}

// humaLiveApprovalEvents streams an "approvals" event with the agent
// requests waiting for the user (as GET /approvals), at once and on each
// change, plus the usual heartbeat. While a window of the app listens here,
// agents' requests can be asked about. It holds no live session scans, so
// every window of the app can keep it open, also while hidden.
func (s *Server) humaLiveApprovalEvents(ctx context.Context, _ *emptyInput) (*huma.StreamResponse, error) {
	if err := s.requireLiveSessions(ctx); err != nil {
		return nil, err
	}
	return &huma.StreamResponse{Body: func(hctx huma.Context) {
		stream, ok := newHumaSSEStream(hctx)
		if !ok {
			writeHumaJSON(hctx, http.StatusInternalServerError,
				apiResponseError{Message: "streaming not supported"})
			return
		}
		ctx, cancel := context.WithCancel(hctx.Context())
		defer cancel()
		approvals := s.liveAgent.approvals.Subscribe(ctx)
		heartbeat := time.NewTicker(sessionwatch.PollInterval * sessionwatch.HeartbeatTicks)
		defer heartbeat.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case list, ok := <-approvals:
				if !ok || !stream.SendJSON("approvals", liveApprovalsResponse{Approvals: list}) {
					return
				}
			case <-heartbeat.C:
				if !stream.Send("heartbeat", time.Now().Format(time.RFC3339)) {
					return
				}
			}
		}
	}}, nil
}

type liveApprovalAnswer struct {
	Allow        bool `json:"allow" doc:"Allow the request; false declines it"`
	DontAskAgain bool `json:"dont_ask_again,omitempty" doc:"With allow, resume agents' sessions without asking from now on: sets ask_before_agent_resume to false in the Live settings. Ignored without allow."`
}

type liveApprovalInput struct {
	ID   string `path:"id" doc:"ID of the waiting request"`
	Body liveApprovalAnswer
}

// humaAnswerLiveApproval answers a waiting question. One no longer waiting
// (answered elsewhere, withdrawn by the agent, or expired) is 404 with code
// approval_gone: nothing was resumed by this answer.
func (s *Server) humaAnswerLiveApproval(ctx context.Context, in *liveApprovalInput) (*noContentOutput, error) {
	if err := s.requireLiveSessions(ctx); err != nil {
		return nil, err
	}
	answer := approval.Answer{Allow: in.Body.Allow, DontAskAgain: in.Body.Allow && in.Body.DontAskAgain}
	approvals := s.liveAgent.approvals
	gone := func(err error) error { return apiErrorWithCode(http.StatusNotFound, "approval_gone", err.Error()) }
	// "Don't ask again" is saved before the answer goes out: a resume must
	// not run on an answer whose setting failed to save.
	if answer.DontAskAgain {
		if !approvals.Waiting(in.ID) {
			return nil, gone(approval.ErrNotPending)
		}
		_, err := s.updateLiveSettings(func(current livecfg.Settings, _ map[string]any) (livecfg.Settings, error) {
			current.AskBeforeAgentResume = false
			return current, nil
		})
		if err != nil {
			return nil, err
		}
	}
	if err := approvals.Answer(in.ID, answer); err != nil {
		return nil, gone(err)
	}
	return &noContentOutput{Status: http.StatusNoContent}, nil
}

type liveAgentResumeRequest struct {
	SessionID string `json:"session_id" minLength:"1" doc:"Claude Code session ID (a lowercase UUID) to resume"`
}

type liveAgentResumeInput struct {
	Body liveAgentResumeRequest
}

type liveAgentResumeResponse struct {
	Terminal   string `json:"terminal" enum:"builtin,iterm,terminal-app,tmux" doc:"Where the session resumed: default_terminal of the Live settings"`
	TerminalID string `json:"terminal_id,omitempty" doc:"The built-in terminal's ID, when it resumed in one"`
	Cwd        string `json:"cwd" doc:"Folder the session resumed in: where its transcript says it ran"`
}

// humaLiveAgentResume resumes a past Claude Code session for an agent, as
// the gate paces them (approval.Gate), and, unless ask_before_agent_resume
// is off, only once the user allows it in the app. The question waits up
// to a minute and shows only what the server knows of the session. The
// session resumes where the user's own do, default_terminal of the Live
// settings, and only in the folder the user was shown; nobody is asked
// about a terminal this platform cannot open.
func (s *Server) humaLiveAgentResume(
	ctx context.Context, in *liveAgentResumeInput,
) (*jsonOutput[liveAgentResumeResponse], error) {
	if err := s.requireLiveControl(ctx); err != nil {
		return nil, err
	}
	id := in.Body.SessionID
	if !pty.IsSessionID(id) {
		return nil, apiError(http.StatusBadRequest, pty.ErrInvalidSessionID.Error())
	}
	_, settings := s.liveLifecycle.current()
	// Nobody is asked about a resume this platform cannot open.
	if settings.DefaultTerminal != livecfg.DefaultTerminal {
		if err := s.liveTerminal.CanOpenTab(settings.DefaultTerminal); err != nil {
			return nil, apiError(http.StatusNotImplemented, err.Error())
		}
	}
	agent := s.liveAgent
	if err := agent.gate.Begin(id); err != nil {
		return nil, liveGateError(err)
	}
	folder, lastActivity, err := s.builtin.launcher.Folder(ctx, id)
	if err != nil {
		return nil, liveBuiltinError("agent resume", err)
	}
	if settings.AskBeforeAgentResume {
		answer, err := agent.approvals.Ask(ctx, approval.Question{
			SessionID: id, Title: s.liveSessionTitle(ctx, id), Folder: folder, LastActivity: lastActivity,
		})
		outcome := approval.Unanswered
		switch {
		case err != nil:
		case answer.Allow:
			outcome = approval.Allowed
		default:
			outcome = approval.Declined
		}
		agent.gate.Answered(id, outcome)
		if err != nil {
			return nil, liveApprovalError(err)
		}
		if !answer.Allow {
			return nil, apiErrorWithCode(http.StatusForbidden, "not_approved", "the user declined this resume in the app")
		}
	}
	resumed, err := s.liveResumeIn(ctx, id, folder, settings.DefaultTerminal)
	if err != nil {
		switch {
		case errors.Is(err, terminal.ErrUnsupported):
			return nil, apiError(http.StatusNotImplemented, err.Error())
		case errors.Is(err, pty.ErrFolderChanged):
			return nil, apiErrorWithCode(http.StatusConflict, "folder_changed", err.Error())
		}
		return nil, liveBuiltinError("agent resume", err)
	}
	return &jsonOutput[liveAgentResumeResponse]{Body: resumed}, nil
}

// liveGateError maps why the gate held an agent's resume back to a 429
// with a code: rate_limited (one every 5 seconds), declined_recently (this
// session was declined), declined_backoff (the user declined a resume
// lately), too_many_requests (3 every 10 minutes).
func liveGateError(err error) error {
	code := "rate_limited"
	switch {
	case errors.Is(err, approval.ErrDeclined):
		code = "declined_recently"
	case errors.Is(err, approval.ErrBackingOff):
		code = "declined_backoff"
	case errors.Is(err, approval.ErrTooMany):
		code = "too_many_requests"
	}
	return apiErrorWithCode(http.StatusTooManyRequests, code, err.Error())
}

// liveResumeIn resumes a session, in folder as the user allowed it, in a
// terminal of the Live settings' choice: a built-in terminal, a terminal
// app's tab, or a detached tmux session named after it.
func (s *Server) liveResumeIn(ctx context.Context, id, folder, choice string) (liveAgentResumeResponse, error) {
	if choice == livecfg.DefaultTerminal {
		launch, err := s.builtin.launcher.Resume(ctx, id, pty.ResumeOptions{Folder: folder})
		if err != nil {
			return liveAgentResumeResponse{}, err
		}
		return liveAgentResumeResponse{Terminal: choice, TerminalID: launch.ID, Cwd: launch.Cwd}, nil
	}
	cwd, err := s.builtin.launcher.ResumeElsewhere(ctx, id, folder, func(ctx context.Context, cwd string, argv []string) error {
		if choice == terminal.AppTmux {
			// tmux 3.0 and later run a command given as several
			// arguments directly. The ID is a UUID: a plain name.
			argv = append([]string{"tmux", "new-session", "-s", "claude-" + id[:8]}, argv...)
		}
		return s.liveTerminal.OpenTab(ctx, terminal.TabRequest{App: choice, Cwd: cwd, Argv: argv})
	})
	if err != nil {
		return liveAgentResumeResponse{}, err
	}
	return liveAgentResumeResponse{Terminal: choice, Cwd: cwd}, nil
}

// liveApprovalError maps why a question got no answer to its status: 409
// no_approver when no window of the app could be asked, 429
// approval_pending while another question waits, 504 approval_timeout
// when nobody answered in time, 503 when the agent gave up first.
func liveApprovalError(err error) error {
	switch {
	case errors.Is(err, approval.ErrNoApprover):
		return apiErrorWithCode(http.StatusConflict, "no_approver", "nobody can allow the resume: open the app and try again")
	case errors.Is(err, approval.ErrBusy):
		return apiErrorWithCode(http.StatusTooManyRequests, "approval_pending", err.Error())
	case errors.Is(err, approval.ErrExpired):
		return apiErrorWithCode(http.StatusGatewayTimeout, "approval_timeout", err.Error())
	default:
		return apiError(http.StatusServiceUnavailable, "the request ended before the user answered")
	}
}

// liveSessionTitle names a session for a question: its title override,
// else the name or first message the archive has for it. It comes from the
// server's own records, never from the agent that asks; line breaks,
// control and formatting characters become spaces.
func (s *Server) liveSessionTitle(ctx context.Context, id string) string {
	if meta := s.liveLifecycle.meta; meta != nil {
		if all, err := meta.All(ctx); err == nil && all[id].Title != "" {
			return plainTitle(all[id].Title)
		}
	}
	session, err := s.db.GetSession(ctx, id)
	if err != nil || session == nil || session.Agent != "claude" {
		return ""
	}
	for _, name := range []*string{session.DisplayName, session.FirstMessage} {
		if name == nil {
			continue
		}
		if title := plainTitle(*name); title != "" {
			return title
		}
	}
	return ""
}

func plainTitle(s string) string {
	words := strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	})
	return stringutil.TruncateRunes(strings.Join(words, " "), maxApprovalTitleRunes, "…")
}
