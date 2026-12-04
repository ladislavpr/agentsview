package server

import (
	"context"
	"errors"
	"net/http"

	"go.kenn.io/agentsview/internal/live/terminal"
	"go.kenn.io/agentsview/internal/live/work"
)

type liveNextActionRequest struct {
	Kind   string `json:"kind" enum:"commit,open_pr,fix_pr,merge_pr" doc:"commit the session's own changes in a repo, open_pr for a branch with unpushed commits, fix_pr or merge_pr for a pull request"`
	Target string `json:"target" minLength:"1" doc:"From the session's own work: a repo path from work.changes (commit) or work.unpushed (open_pr), or a pull request URL from work.prs (fix_pr, merge_pr)"`
}

type liveNextActionInput struct {
	ID   string `path:"id" doc:"Live session ID"`
	Body liveNextActionRequest
}

// humaLiveNextAction types the prompt of a next action into an idle
// session, through the same path as a typed reply. The server builds the
// prompt from the session's work in the live snapshot; the client names
// only the action and its target. Answers 404 for an unknown session, 409
// not_idle unless the session is idle at its prompt, 400 when its work
// offers no such action for the target.
func (s *Server) humaLiveNextAction(ctx context.Context, in *liveNextActionInput) (*noContentOutput, error) {
	if err := s.requireLiveSessions(ctx); err != nil {
		return nil, err
	}
	snap, err := s.live.Snapshot(ctx)
	if err != nil {
		return nil, internalError("live sessions scan", err)
	}
	idx := -1
	for i, sess := range snap.Sessions {
		if sess.ID == in.ID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, apiError(http.StatusNotFound, terminal.ErrNotFound.Error())
	}
	sess := snap.Sessions[idx]
	if !work.CanTakePrompt(sess.PID, string(sess.Status)) {
		return nil, apiErrorWithCode(http.StatusConflict, "not_idle",
			"the session is not idle at its prompt, so a typed prompt could answer something else")
	}
	var sessionWork work.SessionWork
	if sess.Work != nil {
		sessionWork = *sess.Work
	}
	_, settings := s.liveLifecycle.current()
	prompt, err := work.Prompt(sessionWork, work.ActionKind(in.Body.Kind), in.Body.Target, settings.CreatePRPrompt)
	if errors.Is(err, work.ErrNoAction) || errors.Is(err, work.ErrUnsafePrompt) {
		return nil, apiError(http.StatusBadRequest, err.Error())
	}
	if err != nil {
		return nil, internalError("live next action", err)
	}
	if err := s.liveTerminal.SendText(ctx, in.ID, prompt); err != nil {
		return nil, liveTerminalError("next action", err)
	}
	return &noContentOutput{Status: http.StatusNoContent}, nil
}
