package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode"

	"github.com/danielgtaylor/huma/v2"

	"go.kenn.io/agentsview/internal/live/approval"
	"go.kenn.io/agentsview/internal/live/livecfg"
	"go.kenn.io/agentsview/internal/live/pty"
	"go.kenn.io/agentsview/internal/live/terminal"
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
	if err := s.liveAgent.approvals.Answer(in.ID, answer); err != nil {
		return nil, apiErrorWithCode(http.StatusNotFound, "approval_gone", err.Error())
	}
	if answer.DontAskAgain {
		_, err := s.updateLiveSettings(func(current livecfg.Settings, _ map[string]any) (livecfg.Settings, error) {
			current.AskBeforeAgentResume = false
			return current, nil
		})
		if err != nil {
			return nil, err
		}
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

// humaLiveAgentResume resumes a past Claude Code session for an agent:
// one every 5 seconds, not one the user declined in the last 10 minutes,
// and, unless ask_before_agent_resume is off, only once the user allows it
// in the app. The question waits up to a minute and shows only what the
// server knows of the session. The session resumes where the user's own
// do: default_terminal of the Live settings.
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
	agent := s.liveAgent
	if err := agent.gate.Begin(id); err != nil {
		code := "rate_limited"
		if errors.Is(err, approval.ErrDeclined) {
			code = "declined_recently"
		}
		return nil, apiErrorWithCode(http.StatusTooManyRequests, code, err.Error())
	}
	folder, err := s.builtin.launcher.Folder(ctx, id)
	if err != nil {
		return nil, liveBuiltinError("agent resume", err)
	}
	if _, settings := s.liveLifecycle.current(); settings.AskBeforeAgentResume {
		answer, err := agent.approvals.Ask(ctx, approval.Question{
			SessionID: id, Title: s.liveSessionTitle(ctx, id), Folder: folder,
		})
		agent.gate.Answered(id, err == nil && !answer.Allow)
		if err != nil {
			return nil, liveApprovalError(err)
		}
		if !answer.Allow {
			return nil, apiErrorWithCode(http.StatusForbidden, "not_approved", "the user declined this resume in the app")
		}
	}
	_, settings := s.liveLifecycle.current()
	resumed, err := s.liveResumeIn(ctx, id, settings.DefaultTerminal)
	if err != nil {
		if errors.Is(err, terminal.ErrUnsupported) {
			return nil, apiError(http.StatusNotImplemented, err.Error())
		}
		return nil, liveBuiltinError("agent resume", err)
	}
	return &jsonOutput[liveAgentResumeResponse]{Body: resumed}, nil
}

// liveResumeIn resumes a session in a terminal of the Live settings'
// choice: a built-in terminal, a terminal app's tab, or a detached tmux
// session named after it.
func (s *Server) liveResumeIn(ctx context.Context, id, choice string) (liveAgentResumeResponse, error) {
	if choice == livecfg.DefaultTerminal {
		launch, err := s.builtin.launcher.Resume(ctx, id, pty.ResumeOptions{})
		if err != nil {
			return liveAgentResumeResponse{}, err
		}
		return liveAgentResumeResponse{Terminal: choice, TerminalID: launch.ID, Cwd: launch.Cwd}, nil
	}
	cwd, err := s.builtin.launcher.ResumeElsewhere(ctx, id, func(ctx context.Context, cwd string, argv []string) error {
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
