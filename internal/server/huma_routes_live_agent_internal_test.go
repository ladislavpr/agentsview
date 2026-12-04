//go:build !windows

package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/config"
	"go.kenn.io/agentsview/internal/live"
	"go.kenn.io/agentsview/internal/live/approval"
	"go.kenn.io/agentsview/internal/live/lifecycle"
	"go.kenn.io/agentsview/internal/live/livecfg"
)

const agentResumePath = "/api/v1/live/agent/resume"

// agentReply is a response read off the test's goroutine.
type agentReply struct {
	status int
	body   string
	err    error
}

// resumeForAgent asks to resume id as the MCP server does, without
// blocking the test.
func (f *builtinFixture) resumeForAgent(ctx context.Context, id string) <-chan agentReply {
	done := make(chan agentReply, 1)
	go func() {
		body, _ := json.Marshal(map[string]string{"session_id": id})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.url+agentResumePath, bytes.NewReader(body))
		if err != nil {
			done <- agentReply{err: err}
			return
		}
		req.Header.Set("Content-Type", "application/json")
		// As the generated API client does on every request that changes
		// something.
		req.Header.Set("Origin", f.origin)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			done <- agentReply{err: err}
			return
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		done <- agentReply{status: resp.StatusCode, body: string(data), err: err}
	}()
	return done
}

func waitReply(t *testing.T, replies <-chan agentReply) agentReply {
	t.Helper()
	select {
	case r := <-replies:
		require.NoError(t, r.err)
		return r
	case <-time.After(socketHangGuard):
		require.FailNow(t, "the resume request never answered")
		return agentReply{}
	}
}

// watchLive opens the live event stream as the app's window does; header
// adds request headers. It returns the "approvals" events' lists, each
// approval as the JSON object it was sent as.
func (f *builtinFixture) watchLive(t *testing.T, header http.Header) <-chan []map[string]any {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.url+"/api/v1/live/events", nil)
	require.NoError(t, err)
	for name, values := range header {
		req.Header[name] = values
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	require.Equal(t, http.StatusOK, resp.StatusCode)
	lists := make(chan []map[string]any, 16)
	go func() {
		defer close(lists)
		r := bufio.NewReader(resp.Body)
		event := ""
		for {
			raw, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line := strings.TrimRight(raw, "\n")
			switch {
			case strings.HasPrefix(line, "event: "):
				event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: ") && event == "approvals":
				var body struct {
					Approvals []map[string]any `json:"approvals"`
				}
				if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &body) != nil {
					return
				}
				lists <- body.Approvals
			}
		}
	}()
	return lists
}

// readApprovals returns the next "approvals" event's list.
func readApprovals(t *testing.T, lists <-chan []map[string]any) []map[string]any {
	t.Helper()
	select {
	case list, ok := <-lists:
		require.True(t, ok, "the live stream ended")
		return list
	case <-time.After(socketHangGuard):
		require.FailNow(t, "no approvals event came")
		return nil
	}
}

// askedAbout waits for the question an agent's resume raises, failing with
// the resume's answer when it comes first.
func askedAbout(t *testing.T, lists <-chan []map[string]any, reply <-chan agentReply) map[string]any {
	t.Helper()
	select {
	case list, ok := <-lists:
		require.True(t, ok, "the live stream ended")
		require.Len(t, list, 1)
		return list[0]
	case r := <-reply:
		require.FailNow(t, "the resume answered without asking", "%d %s %v", r.status, r.body, r.err)
	case <-time.After(socketHangGuard):
		require.FailNow(t, "no question came")
	}
	return nil
}

// liveConfig writes config.toml in the fixture's data folder before the
// server reads it.
func liveConfig(content string) func(*config.Config) {
	return func(cfg *config.Config) {
		if err := os.WriteFile(filepath.Join(cfg.DataDir, "config.toml"), []byte(content), 0o600); err != nil {
			panic(err)
		}
	}
}

func TestAgentResumeOnceTheUserAllows(t *testing.T) {
	f := newBuiltinFixture(t)
	cwd := t.TempDir()
	f.writeTranscript(t, builtinTestSessionID, cwd)
	_, err := f.srv.liveLifecycle.meta.Set(t.Context(), builtinTestSessionID, lifecycle.MetaUpdate{Title: new("Fix the login form")})
	require.NoError(t, err)
	window := f.watchLive(t, nil)
	assert.Empty(t, readApprovals(t, window), "a window learns at once that nothing waits")

	reply := f.resumeForAgent(t.Context(), builtinTestSessionID)
	question := askedAbout(t, window, reply)
	assert.ElementsMatch(t, []string{"id", "session_id", "title", "folder", "expires_at"}, keysOf(question),
		"the question holds the server's own data only")
	assert.Equal(t, builtinTestSessionID, question["session_id"])
	assert.Equal(t, "Fix the login form", question["title"])
	assert.Equal(t, cwd, question["folder"])
	status, data := f.do(t, http.MethodGet, "/api/v1/live/approvals", nil)
	require.Equal(t, http.StatusOK, status, string(data))
	assert.Contains(t, string(data), question["id"].(string))
	assert.Empty(t, f.srv.builtin.host.List(), "nothing runs before the user answers")

	status, data = f.do(t, http.MethodPost, "/api/v1/live/approvals/"+question["id"].(string),
		map[string]bool{"allow": true, "dont_ask_again": true})
	require.Equal(t, http.StatusNoContent, status, string(data))

	got := waitReply(t, reply)
	require.Equal(t, http.StatusOK, got.status, got.body)
	var resumed liveAgentResumeResponse
	require.NoError(t, json.Unmarshal([]byte(got.body), &resumed))
	assert.Equal(t, "builtin", resumed.Terminal)
	assert.Equal(t, cwd, resumed.Cwd)
	require.NotEmpty(t, resumed.TerminalID)
	waitTerminalOutput(t, f.srv.builtin.host, resumed.TerminalID, "ran: claude --resume "+builtinTestSessionID)
	assert.Empty(t, readApprovals(t, window), "the question is gone")

	settings, _, err := livecfg.Read(livecfg.Path(f.dataDir))
	require.NoError(t, err)
	assert.False(t, settings.AskBeforeAgentResume, "don't ask again is saved")
	status, data = f.do(t, http.MethodGet, "/api/v1/live/settings", nil)
	require.Equal(t, http.StatusOK, status, string(data))
	assert.Contains(t, string(data), `"ask_before_agent_resume":false`)

	status, data = f.do(t, http.MethodPost, "/api/v1/live/approvals/"+question["id"].(string), map[string]bool{"allow": true})
	assert.Equal(t, http.StatusNotFound, status, "an answered question takes no second answer")
	assert.Contains(t, string(data), "approval_gone")
}

func keysOf(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

func TestAgentResumeTheUserDeclines(t *testing.T) {
	f := newBuiltinFixture(t)
	f.writeTranscript(t, builtinTestSessionID, t.TempDir())
	window := f.watchLive(t, nil)
	readApprovals(t, window)

	reply := f.resumeForAgent(t.Context(), builtinTestSessionID)
	question := askedAbout(t, window, reply)
	status, data := f.do(t, http.MethodPost, "/api/v1/live/approvals/"+question["id"].(string),
		map[string]bool{"allow": false, "dont_ask_again": true})
	require.Equal(t, http.StatusNoContent, status, string(data))

	got := waitReply(t, reply)
	assert.Equal(t, http.StatusForbidden, got.status, got.body)
	assert.Contains(t, got.body, "not_approved")
	assert.Empty(t, f.srv.builtin.host.List())
	settings, _, err := livecfg.Read(livecfg.Path(f.dataDir))
	require.NoError(t, err)
	assert.True(t, settings.AskBeforeAgentResume, "don't ask again counts only with allow")

	again := waitReply(t, f.resumeForAgent(t.Context(), builtinTestSessionID))
	assert.Equal(t, http.StatusTooManyRequests, again.status, again.body)
	assert.Contains(t, again.body, "rate_limited", "one agent resume every 5 seconds")
}

func TestAgentResumeWithoutAWindowRefusesAtOnce(t *testing.T) {
	f := newBuiltinFixture(t)
	f.writeTranscript(t, builtinTestSessionID, t.TempDir())
	// A window reached through a proxy cannot answer: it does not count.
	f.watchLive(t, http.Header{"X-Forwarded-For": {"192.0.2.7"}})

	got := waitReply(t, f.resumeForAgent(t.Context(), builtinTestSessionID))
	assert.Equal(t, http.StatusConflict, got.status, got.body)
	assert.Contains(t, got.body, "no_approver")
	assert.Empty(t, f.srv.builtin.host.List())
}

func TestAgentResumeWithoutAsking(t *testing.T) {
	f := newBuiltinFixture(t, liveConfig("[live]\nask_before_agent_resume = false\n"))
	cwd := t.TempDir()
	f.writeTranscript(t, builtinTestSessionID, cwd)
	other := "cccccccc-0000-4000-8000-000000000003"
	f.writeTranscript(t, other, cwd)

	got := waitReply(t, f.resumeForAgent(t.Context(), builtinTestSessionID))
	require.Equal(t, http.StatusOK, got.status, got.body)
	assert.Len(t, f.srv.builtin.host.List(), 1)
	assert.Empty(t, f.srv.liveAgent.approvals.List())

	again := waitReply(t, f.resumeForAgent(t.Context(), other))
	assert.Equal(t, http.StatusTooManyRequests, again.status, again.body)
	assert.Contains(t, again.body, "rate_limited")
	assert.Len(t, f.srv.builtin.host.List(), 1)
}

func TestAgentResumeRefusals(t *testing.T) {
	running := "dddddddd-0000-4000-8000-000000000004"
	tests := []struct {
		name     string
		id       string
		want     int
		wantCode string
	}{
		{"not a session ID", "../etc", http.StatusBadRequest, ""},
		{"an upper-case ID", strings.ToUpper(builtinTestSessionID), http.StatusBadRequest, ""},
		{"no transcript", "eeeeeeee-0000-4000-8000-000000000005", http.StatusNotFound, ""},
		{"a running session", running, http.StatusConflict, "session_running"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newBuiltinFixture(t)
			f.writeTranscript(t, running, t.TempDir())
			session := liveTestSession(live.StatusIdle)
			session.ID = running
			f.src.set(session)
			window := f.watchLive(t, nil)
			readApprovals(t, window)

			got := waitReply(t, f.resumeForAgent(t.Context(), tt.id))
			assert.Equal(t, tt.want, got.status, got.body)
			if tt.wantCode != "" {
				assert.Contains(t, got.body, tt.wantCode)
			}
			assert.Empty(t, f.srv.liveAgent.approvals.List(), "nobody is asked about what cannot resume")
			assert.Empty(t, f.srv.builtin.host.List())
		})
	}
}

func TestLiveAgentRoutesRefuseCallersOffThisMachine(t *testing.T) {
	f := newLiveFixture(t, &liveTestSource{})
	routes := []struct{ method, path string }{
		{http.MethodGet, "/api/v1/live/approvals"},
		{http.MethodPost, "/api/v1/live/approvals/some-id"},
		{http.MethodPost, agentResumePath},
		{http.MethodGet, "/api/v1/live/import-legacy"},
		{http.MethodPost, "/api/v1/live/import-legacy"},
	}
	callers := []struct {
		name string
		opt  syncRouteRequestOption
	}{
		{"another machine", withRemoteAddr("192.0.2.7:51000")},
		{"through a proxy", func(r *http.Request) { r.Header.Set("X-Forwarded-For", "192.0.2.7") }},
	}
	for _, route := range routes {
		for _, caller := range callers {
			t.Run(route.method+" "+route.path+" from "+caller.name, func(t *testing.T) {
				rec := serveJSON(t, f.handler, route.method, route.path, map[string]any{"session_id": builtinTestSessionID, "allow": true}, caller.opt)
				assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
				assert.Contains(t, rec.Body.String(), "only available to this machine")
			})
		}
	}
}

func TestLiveApprovalErrors(t *testing.T) {
	for _, tt := range []struct {
		err    error
		status int
		code   string
	}{
		{approval.ErrNoApprover, http.StatusConflict, "no_approver"},
		{approval.ErrBusy, http.StatusTooManyRequests, "approval_pending"},
		{approval.ErrExpired, http.StatusGatewayTimeout, "approval_timeout"},
		{context.Canceled, http.StatusServiceUnavailable, ""},
	} {
		t.Run(fmt.Sprint(tt.err), func(t *testing.T) {
			var apiErr *apiResponseError
			require.True(t, errors.As(liveApprovalError(tt.err), &apiErr))
			assert.Equal(t, tt.status, apiErr.Status)
			assert.Equal(t, tt.code, apiErr.Code)
		})
	}
}

func TestPlainTitle(t *testing.T) {
	for in, want := range map[string]string{
		"Fix the\nlogin\tform":     "Fix the login form",
		"evil‮txt.exe \x1b[31mred": "evil txt.exe [31mred",
		"   ":                      "",
		strings.Repeat("a", 130):   strings.Repeat("a", 120) + "…",
	} {
		assert.Equal(t, want, plainTitle(in), in)
	}
}
