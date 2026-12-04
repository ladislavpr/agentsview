package servicehttp

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/url"
	"time"

	"go.kenn.io/agentsview/internal/apiclient"
	"go.kenn.io/agentsview/internal/service"
)

// liveResumeWait bounds an agent's resume: the daemon asks the user and
// waits up to a minute for the answer, then opens the terminal.
const liveResumeWait = 2 * time.Minute

// liveRefusal is the daemon's answer to a live request it did not carry
// out. Its message is the daemon's own, for the agent to read; it unwraps
// to the HTTP status error, so a 4xx answer still shows a serving daemon.
type liveRefusal struct {
	message string
	cause   *httpStatusError
}

func (e *liveRefusal) Error() string { return e.message }
func (e *liveRefusal) Unwrap() error { return e.cause }

// liveError turns a non-200 answer into a liveRefusal; err is the
// client's own error, which only a 200 answer leaves to report. The
// daemon's code, when it sent one (declined_backoff, too_many_requests,
// not_approved, ...), follows the message in brackets, for the agent to
// tell the refusals apart.
func liveError(response *http.Response, body []byte, err error) error {
	if response.StatusCode == http.StatusOK {
		return err
	}
	cause := &httpStatusError{method: response.Request.Method, path: response.Request.URL.RequestURI(), statusCode: response.StatusCode, body: body}
	message := notImplementedMessage(body)
	if message == "" {
		message = response.Status
	}
	var coded struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(body, &coded) == nil && coded.Code != "" {
		message += " [" + coded.Code + "]"
	}
	return &liveRefusal{message: message, cause: cause}
}

func (b *httpBackend) LiveSessions(ctx context.Context) ([]service.LiveSession, error) {
	api, err := b.apiClient(b.client)
	if err != nil {
		return nil, err
	}
	response, err := api.GetAPIV1LiveSessionsWithResponse(ctx)
	if response == nil {
		return nil, err
	}
	if err := liveError(response.HTTPResponse, response.Body, err); err != nil {
		return nil, err
	}
	if response.JSON200 == nil {
		return nil, errors.New("live sessions: empty answer")
	}
	sessions := make([]service.LiveSession, 0, len(response.JSON200.Sessions))
	for _, s := range response.JSON200.Sessions {
		session := service.LiveSession{
			ID: s.ID, Status: string(s.Status), Title: deref(s.Title), Project: s.Project, Cwd: s.Cwd,
			Branch: deref(s.Branch), LastActivity: deref(s.LastActivity), Stale: s.Stale, Terminal: s.Terminal.AppName,
		}
		if s.Work != nil {
			for _, pr := range s.Work.Prs {
				if !pr.Hidden {
					session.PRs = append(session.PRs, pr.URL)
				}
			}
		}
		sessions = append(sessions, session)
	}
	return sessions, nil
}

func (b *httpBackend) FocusLiveSession(ctx context.Context, id string) (*service.LiveFocus, error) {
	api, err := b.apiClient(b.client)
	if err != nil {
		return nil, err
	}
	response, err := api.PostAPIV1LiveSessionsIDFocusWithResponse(ctx, &apiclient.PostAPIV1LiveSessionsIDFocusRequestOptions{
		PathParams: &apiclient.PostAPIV1LiveSessionsIDFocusPath{ID: url.PathEscape(id)},
	})
	if response == nil {
		return nil, err
	}
	if err := liveError(response.HTTPResponse, response.Body, err); err != nil {
		return nil, err
	}
	if response.JSON200 == nil {
		return nil, errors.New("focus: empty answer")
	}
	return &service.LiveFocus{BuiltinTerminal: deref(response.JSON200.BuiltinTerminal)}, nil
}

func (b *httpBackend) ResumeLiveSession(ctx context.Context, id string) (*service.LiveResume, error) {
	if err := b.requireAPIVersion(ctx, service.LiveAgentAPIVersion, "resuming sessions for agents"); err != nil {
		return nil, err
	}
	api, err := b.apiClient(b.longRunningClient)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, liveResumeWait)
	defer cancel()
	response, err := api.PostAPIV1LiveAgentResumeWithResponse(ctx, &apiclient.PostAPIV1LiveAgentResumeRequestOptions{
		Body: &apiclient.PostAPIV1LiveAgentResumeBody{SessionID: id},
	})
	if response == nil {
		return nil, err
	}
	if err := liveError(response.HTTPResponse, response.Body, err); err != nil {
		return nil, err
	}
	if response.JSON200 == nil {
		return nil, errors.New("resume: empty answer")
	}
	out := response.JSON200
	return &service.LiveResume{Terminal: string(out.Terminal), TerminalID: deref(out.TerminalID), Cwd: out.Cwd}, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
