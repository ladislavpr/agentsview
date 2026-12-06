package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"go.kenn.io/agentsview/internal/live"
	"go.kenn.io/agentsview/internal/live/terminal"
	"go.kenn.io/agentsview/internal/live/work"
)

type liveNextActionRequest struct {
	Kind   string   `json:"kind" enum:"commit,commit_all,open_pr,fix_pr,merge_pr" doc:"commit the session's own changes in a repo, commit_all every change in a repo where it has none of its own (after the user confirmed them), open_pr for a branch with unpushed commits, fix_pr or merge_pr for a pull request"`
	Target string   `json:"target" minLength:"1" doc:"From the session's own work: a repo path from work.changes (commit, commit_all) or work.unpushed (open_pr), or a pull request URL from work.prs (fix_pr, merge_pr)"`
	Paths  []string `json:"paths,omitempty" maxItems:"20" doc:"commit_all only: the files the user confirmed, as the repo's other_paths listed them"`
	Fixes  []string `json:"fixes,omitempty" maxItems:"5" enum:"conflicts,behind,failing_checks,unresolved_threads,changes_requested" doc:"fix_pr only: the fixes to ask for, from the pull request's fixes; left out, all of them. Ones it no longer needs are dropped; when none is left the request is refused"`
}

type liveNextActionInput struct {
	ID   string `path:"id" doc:"Live session ID"`
	Body liveNextActionRequest
}

// humaLiveNextAction types the prompt of a next action into an idle
// session, through the same path as a typed reply. The server builds the
// prompt from the session's work in the live snapshot; the client names
// only the action and its target. The session is judged by a scan made
// for the request, and gets one prompt at a time (live.Monitor.Prompt).
// Answers 404 for an unknown session, 409 not_idle unless the session is
// idle at its prompt and done with the last prompt sent, 409 stale_work
// for a pull request action on work read too long ago, 409 changed_files
// for a commit_all whose confirmed paths are no longer the repo's
// uncommitted changes, 400 when its work offers no such action for the
// target.
func (s *Server) humaLiveNextAction(ctx context.Context, in *liveNextActionInput) (*noContentOutput, error) {
	if err := s.requireLiveSessions(ctx); err != nil {
		return nil, err
	}
	kind := work.ActionKind(in.Body.Kind)
	_, settings := s.liveLifecycle.current()
	var sendErr error
	err := s.live.Prompt(ctx, in.ID, func(sess live.Session) (string, error) {
		if sess.Work == nil {
			return "", work.ErrNoAction
		}
		if err := work.CheckWorkAge(kind, time.Since(sess.WorkReadAt)); err != nil {
			return "", err
		}
		chosen := in.Body.Paths
		if kind == work.ActionFixPR {
			chosen = in.Body.Fixes
		}
		return work.Prompt(*sess.Work, kind, in.Body.Target, chosen, settings.CreatePRPrompt)
	}, func(ctx context.Context, prompt string) error {
		sendErr = s.liveTerminal.SendText(ctx, in.ID, prompt)
		return sendErr
	})
	switch {
	case err == nil:
		return &noContentOutput{Status: http.StatusNoContent}, nil
	case sendErr != nil:
		return nil, liveTerminalError("next action", sendErr)
	case errors.Is(err, live.ErrSessionNotFound):
		return nil, apiError(http.StatusNotFound, terminal.ErrNotFound.Error())
	case errors.Is(err, live.ErrNotIdle):
		return nil, apiErrorWithCode(http.StatusConflict, "not_idle", err.Error())
	case errors.Is(err, work.ErrStaleWork):
		return nil, apiErrorWithCode(http.StatusConflict, "stale_work", err.Error())
	case errors.Is(err, work.ErrChangedFiles):
		return nil, apiErrorWithCode(http.StatusConflict, "changed_files", err.Error())
	case errors.Is(err, work.ErrNoAction) || errors.Is(err, work.ErrUnsafePrompt):
		return nil, apiError(http.StatusBadRequest, err.Error())
	}
	return nil, internalError("live next action", err)
}
