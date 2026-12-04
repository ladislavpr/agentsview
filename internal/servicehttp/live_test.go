package servicehttp

import (
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/service"
)

const liveTestID = "aaaaaaaa-0000-4000-8000-000000000001"

// liveDaemon answers the live routes as the daemon does and records what
// it was asked.
type liveDaemon struct {
	requests []string
	origins  []string
	bodies   []string
	status   int
	answer   string
}

func (d *liveDaemon) serve(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		d.requests = append(d.requests, r.Method+" "+r.URL.Path)
		d.origins = append(d.origins, r.Header.Get("Origin"))
		d.bodies = append(d.bodies, string(body))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(d.status)
		_, _ = io.WriteString(w, d.answer)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func liveBackend(url string) service.LiveService {
	return NewHTTPBackendForServer(url, "", HTTPServerCapabilities{APIVersion: service.LiveAgentAPIVersion}).(service.LiveService)
}

func TestHTTPLiveSessions(t *testing.T) {
	d := &liveDaemon{status: http.StatusOK, answer: `{"scanned_at":"2026-12-04T10:00:00Z","sessions":[
		{"id":"` + liveTestID + `","pid":101,"cwd":"/work/app","project":"app","branch":"main","status":"waiting",
		 "status_from_registry":false,"last_activity":"2026-12-04T09:59:00Z","title":"Dark mode",
		 "preview":{"last_user_message":"secret prompt","assistant_is_newer":false,"last_tools":[],"message_count":3},
		 "pending_tool_use":false,"stale":true,"orphaned":false,"terminal":{"app":"iterm","app_name":"iTerm2"},
		 "work":{"repos":[],"changes":[],"unpushed":[],"prs":[
		   {"url":"https://example.com/o/r/pull/1","label":"r#1","ready_to_merge":false,"fixes":[],"hidden":false},
		   {"url":"https://example.com/o/r/pull/2","label":"r#2","ready_to_merge":false,"fixes":[],"hidden":true}]}},
		{"id":"pid-202","pid":202,"cwd":"/work/b","project":"b","status":"working","status_from_registry":true,
		 "preview":{"assistant_is_newer":false,"last_tools":[],"message_count":0},"pending_tool_use":false,
		 "stale":false,"orphaned":false,"terminal":{"app":"builtin","app_name":"Built-in","id":"t1"}}]}`}

	sessions, err := liveBackend(d.serve(t)).LiveSessions(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"GET /api/v1/live/sessions"}, d.requests)
	assert.Equal(t, []service.LiveSession{
		{
			ID: liveTestID, Status: "waiting", Title: "Dark mode", Project: "app", Cwd: "/work/app", Branch: "main",
			LastActivity: "2026-12-04T09:59:00Z", Stale: true, Terminal: "iTerm2",
			PRs: []string{"https://example.com/o/r/pull/1"},
		},
		{ID: "pid-202", Status: "working", Project: "b", Cwd: "/work/b", Terminal: "Built-in"},
	}, sessions, "folded pull requests and the conversation preview stay out")
}

func TestHTTPFocusLiveSession(t *testing.T) {
	d := &liveDaemon{status: http.StatusOK, answer: `{"builtin_terminal":"t1"}`}
	focus, err := liveBackend(d.serve(t)).FocusLiveSession(t.Context(), liveTestID)
	require.NoError(t, err)
	assert.Equal(t, &service.LiveFocus{BuiltinTerminal: "t1"}, focus)
	assert.Equal(t, []string{"POST /api/v1/live/sessions/" + liveTestID + "/focus"}, d.requests)
	assert.NotEmpty(t, d.origins[0], "the daemon refuses a POST without an Origin")
}

func TestHTTPResumeLiveSession(t *testing.T) {
	d := &liveDaemon{status: http.StatusOK, answer: `{"terminal":"builtin","terminal_id":"t9","cwd":"/work/app"}`}
	resumed, err := liveBackend(d.serve(t)).ResumeLiveSession(t.Context(), liveTestID)
	require.NoError(t, err)
	assert.Equal(t, &service.LiveResume{Terminal: "builtin", TerminalID: "t9", Cwd: "/work/app"}, resumed)
	assert.Equal(t, []string{"POST /api/v1/live/agent/resume"}, d.requests)
	var body map[string]string
	require.NoError(t, json.Unmarshal([]byte(d.bodies[0]), &body))
	assert.Equal(t, map[string]string{"session_id": liveTestID}, body)
	assert.NotEmpty(t, d.origins[0])
}

func TestHTTPResumeLiveSessionRefusals(t *testing.T) {
	for _, tt := range []struct {
		name     string
		status   int
		answer   string
		want     string
		rejected bool
	}{
		{"declined", http.StatusForbidden, `{"error":"the user declined this resume in the app","code":"not_approved"}`, "the user declined this resume in the app [not_approved]", true},
		{"no window", http.StatusConflict, `{"error":"nobody can allow the resume: open the app and try again","code":"no_approver"}`, "nobody can allow the resume: open the app and try again [no_approver]", true},
		{"unknown session", http.StatusNotFound, `{"error":"no transcript of this session"}`, "no transcript of this session", true},
		{"unanswered", http.StatusGatewayTimeout, `{"error":"nobody answered","code":"approval_timeout"}`, "nobody answered [approval_timeout]", false},
		{"backing off", http.StatusTooManyRequests, `{"error":"the user declined a resume recently (try again in 2m0s)","code":"declined_backoff"}`, "the user declined a resume recently (try again in 2m0s) [declined_backoff]", true},
		{"too many", http.StatusTooManyRequests, `{"error":"agents may ask to resume 3 sessions every 10 minutes (try again in 7m0s)","code":"too_many_requests"}`, "agents may ask to resume 3 sessions every 10 minutes (try again in 7m0s) [too_many_requests]", true},
		{"not JSON", http.StatusBadGateway, `upstream gone`, "upstream gone", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := &liveDaemon{status: tt.status, answer: tt.answer}
			_, err := liveBackend(d.serve(t)).ResumeLiveSession(t.Context(), liveTestID)
			require.Error(t, err)
			assert.Equal(t, tt.want, err.Error(), "the agent reads the daemon's own reason")
			assert.Equal(t, tt.rejected, IsRequestRejected(err), "a 4xx answer shows a serving daemon")
		})
	}
}

func TestHTTPResumeLiveSessionNeedsANewDaemon(t *testing.T) {
	d := &liveDaemon{status: http.StatusOK}
	old := NewHTTPBackendForServer(d.serve(t), "", HTTPServerCapabilities{APIVersion: service.LiveAgentAPIVersion - 1}).(service.LiveService)
	_, err := old.ResumeLiveSession(t.Context(), liveTestID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not support resuming sessions for agents")
	assert.Empty(t, d.requests)
}
