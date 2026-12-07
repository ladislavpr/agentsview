package server

import (
	"encoding/json/v2"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/live"
	"go.kenn.io/agentsview/internal/live/livecfg"
	"go.kenn.io/agentsview/internal/live/work"
)

const testPRURL = "https://github.com/acme/app/pull/7"

// liveWorkSession is an idle session in tmux pane %5 whose work offers
// every kind of next action, each with its own target.
func liveWorkSession() live.Session {
	s := liveTmuxSession()
	s.Status = live.StatusIdle
	s.Work = &work.SessionWork{
		Root:   "/work/alpha",
		Branch: "dark-mode",
		Repos:  []work.RepoRef{},
		Changes: []work.RepoChanges{
			{Path: "/work/alpha", Name: "alpha", Branch: "dark-mode", OwnFiles: []string{"theme.go", "theme_test.go"}},
			{Path: "/work/beta", Name: "beta", OwnFiles: []string{}, OtherFiles: 3, OtherPaths: []string{"a.go", "b.go", "c.go"}},
		},
		Unpushed: []work.RepoRef{{Path: "/work/alpha", Name: "alpha", Branch: "dark-mode"}},
		PRs: []work.SessionPR{{
			URL:    testPRURL,
			Label:  "app#7",
			Status: &work.PRStatus{URL: testPRURL, State: "OPEN", Checks: "failing", Mergeable: "MERGEABLE", MergeStateStatus: "BLOCKED"},
			Fixes:  []work.FixItem{{Kind: work.FixFailingChecks, Count: 2, Blocking: true}},
		}},
	}
	s.WorkReadAt = time.Now()
	return s
}

func nextActionPath(id string) string {
	return "/api/v1/live/sessions/" + id + "/next-action"
}

func TestLiveNextActionTypesThePromptBuiltFromTheWork(t *testing.T) {
	tests := []struct {
		name     string
		createPR string
		body     map[string]any
		typed    string
	}{
		{
			name:  "commit the session's own files",
			body:  map[string]any{"kind": "commit", "target": "/work/alpha"},
			typed: "Commit your uncommitted changes in /work/alpha (branch dark-mode): theme.go, theme_test.go.",
		},
		{
			name:  "commit every change where the session has none of its own",
			body:  map[string]any{"kind": "commit_all", "target": "/work/beta", "paths": []string{"a.go", "b.go", "c.go"}},
			typed: "Commit all uncommitted changes in /work/beta: the 3 entries `git status --porcelain --ignore-submodules=dirty --no-renames` lists there. I checked them: commit them even where you did not make the change yourself. If it lists a different number, commit nothing and tell me.",
		},
		{
			name: "open a pull request",
			body: map[string]any{"kind": "open_pr", "target": "/work/alpha"},
			typed: "Branch dark-mode in /work/alpha has commits that no open pull request contains:" +
				" push them, and open a pull request for the branch if it has no open one.",
		},
		{
			name:     "open a pull request with the configured prompt",
			createPR: "/create-pr",
			body:     map[string]any{"kind": "open_pr", "target": "/work/alpha"},
			typed:    "/create-pr for branch dark-mode in /work/alpha",
		},
		{
			name:  "fix a pull request",
			body:  map[string]any{"kind": "fix_pr", "target": testPRURL},
			typed: "Please work on this pull request. " + testPRURL + ": fix the 2 failing checks. Push when done.",
		},
		{
			name:  "fix what the user chose on a pull request",
			body:  map[string]any{"kind": "fix_pr", "target": testPRURL, "fixes": []string{"failing_checks"}},
			typed: "Please work on this pull request. " + testPRURL + ": fix the 2 failing checks. Push when done.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, runner := newLiveTerminalFixture(t, liveWorkSession())
			settings := livecfg.Defaults()
			settings.CreatePRPrompt = tt.createPR
			f.srv.liveLifecycle.set(nil, settings)

			w := serveJSON(t, f.handler, http.MethodPost, nextActionPath(liveWorkSession().ID), tt.body)
			require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
			assert.Equal(t, []string{
				"tmux send-keys -t %5 -l -- " + tt.typed,
				"tmux send-keys -t %5 Enter",
			}, runner.sent())
		})
	}
}

func TestLiveNextActionRefuses(t *testing.T) {
	waiting := liveWorkSession()
	waiting.ID, waiting.Status = "waiting", live.StatusWaiting
	working := liveWorkSession()
	working.ID, working.Status = "working", live.StatusWorking
	noWork := liveWorkSession()
	noWork.ID, noWork.Work = "no-work", nil
	unsafe := liveWorkSession()
	unsafe.ID = "unsafe"
	unsafe.Work.Changes[0].OwnFiles = []string{"theme\x1b[2J.go"}
	id := liveWorkSession().ID

	tests := []struct {
		name     string
		id       string
		body     map[string]any
		want     int
		wantCode string
	}{
		{name: "waiting at a permission prompt", id: "waiting", body: map[string]any{"kind": "commit", "target": "/work/alpha"}, want: http.StatusConflict, wantCode: "not_idle"},
		{name: "working", id: "working", body: map[string]any{"kind": "commit", "target": "/work/alpha"}, want: http.StatusConflict, wantCode: "not_idle"},
		{name: "unknown session", id: "nope", body: map[string]any{"kind": "commit", "target": "/work/alpha"}, want: http.StatusNotFound},
		{name: "unknown kind", id: id, body: map[string]any{"kind": "push", "target": "/work/alpha"}, want: http.StatusBadRequest},
		{name: "no target", id: id, body: map[string]any{"kind": "commit", "target": ""}, want: http.StatusBadRequest},
		{name: "repo outside the session's work", id: id, body: map[string]any{"kind": "commit", "target": "/etc"}, want: http.StatusBadRequest},
		{name: "repo with only other sessions' changes", id: id, body: map[string]any{"kind": "commit", "target": "/work/beta"}, want: http.StatusBadRequest},
		{name: "commit all where the session has its own files", id: id, body: map[string]any{"kind": "commit_all", "target": "/work/alpha"}, want: http.StatusBadRequest},
		{name: "commit all of files the user did not confirm", id: id, body: map[string]any{"kind": "commit_all", "target": "/work/beta", "paths": []string{"a.go", "b.go"}}, want: http.StatusConflict, wantCode: "changed_files"},
		{name: "commit all without the confirmed files", id: id, body: map[string]any{"kind": "commit_all", "target": "/work/beta"}, want: http.StatusConflict, wantCode: "changed_files"},
		{name: "pull request outside the session's work", id: id, body: map[string]any{"kind": "fix_pr", "target": "https://github.com/acme/app/pull/8"}, want: http.StatusBadRequest},
		{name: "fixes the pull request no longer needs", id: id, body: map[string]any{"kind": "fix_pr", "target": testPRURL, "fixes": []string{"conflicts"}}, want: http.StatusBadRequest},
		{name: "a fix that does not exist", id: id, body: map[string]any{"kind": "fix_pr", "target": testPRURL, "fixes": []string{"everything"}}, want: http.StatusBadRequest},
		{name: "no fix chosen", id: id, body: map[string]any{"kind": "fix_pr", "target": testPRURL, "fixes": []string{}}, want: http.StatusBadRequest},
		{name: "files for a fix", id: id, body: map[string]any{"kind": "fix_pr", "target": testPRURL, "paths": []string{"a.go"}}, want: http.StatusBadRequest},
		{name: "fixes for a commit", id: id, body: map[string]any{"kind": "commit", "target": "/work/alpha", "fixes": []string{"failing_checks"}}, want: http.StatusBadRequest},
		{name: "merge a pull request that is not ready", id: id, body: map[string]any{"kind": "merge_pr", "target": testPRURL}, want: http.StatusBadRequest},
		{name: "work not read yet", id: "no-work", body: map[string]any{"kind": "commit", "target": "/work/alpha"}, want: http.StatusBadRequest},
		{name: "control character in a file name", id: "unsafe", body: map[string]any{"kind": "commit", "target": "/work/alpha"}, want: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, runner := newLiveTerminalFixture(t, liveWorkSession(), waiting, working, noWork, unsafe)
			w := serveJSON(t, f.handler, http.MethodPost, nextActionPath(tt.id), tt.body)
			require.Equal(t, tt.want, w.Code, w.Body.String())
			if tt.wantCode != "" {
				assert.Contains(t, w.Body.String(), `"code":"`+tt.wantCode+`"`)
			}
			assert.Empty(t, runner.sent(), "nothing is typed")
		})
	}
}

func TestLiveNextActionTypesOnePromptUntilTheSessionTookIt(t *testing.T) {
	f, runner := newLiveTerminalFixture(t, liveWorkSession())
	path := nextActionPath(liveWorkSession().ID)

	w := serveJSON(t, f.handler, http.MethodPost, path, map[string]string{"kind": "commit", "target": "/work/alpha"})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	// The session still shows idle: it may not have started on the commit,
	// and could be about to ask for a permission the next prompt answers.
	w = serveJSON(t, f.handler, http.MethodPost, path, map[string]string{"kind": "open_pr", "target": "/work/alpha"})

	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"code":"not_idle"`)
	assert.Equal(t, []string{
		"tmux send-keys -t %5 -l -- Commit your uncommitted changes in /work/alpha (branch dark-mode): theme.go, theme_test.go.",
		"tmux send-keys -t %5 Enter",
	}, runner.sent())
}

func TestLiveNextActionRefusesPullRequestActionsOnOldWork(t *testing.T) {
	old := liveWorkSession()
	old.WorkReadAt = time.Now().Add(-time.Minute)
	f, runner := newLiveTerminalFixture(t, old)
	path := nextActionPath(old.ID)

	w := serveJSON(t, f.handler, http.MethodPost, path, map[string]string{"kind": "fix_pr", "target": testPRURL})
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"code":"stale_work"`)
	assert.Empty(t, runner.sent())

	w = serveJSON(t, f.handler, http.MethodPost, path, map[string]string{"kind": "commit", "target": "/work/alpha"})
	assert.Equal(t, http.StatusNoContent, w.Code, "a commit reads the files, not a status: "+w.Body.String())
}

func TestLiveNextActionUnavailableOutsideLocalDaemon(t *testing.T) {
	f, runner := newLiveTerminalFixture(t, liveWorkSession())
	require.NoError(t, f.db.ClearHostSources(t.Context()))
	require.NoError(t, f.db.EnableArchiveOnly(t.Context()))

	w := serveJSON(t, f.handler, http.MethodPost, nextActionPath(liveWorkSession().ID),
		map[string]string{"kind": "commit", "target": "/work/alpha"})
	assert.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	assert.Empty(t, runner.lines, "nothing runs")
}

func TestLiveSessionsCarryTheirWork(t *testing.T) {
	src := &liveTestSource{}
	unread := liveTestSession(live.StatusIdle)
	unread.ID = "unread"
	src.set(liveWorkSession(), unread)
	f := newLiveFixture(t, src)

	w := serveJSON(t, f.handler, http.MethodGet, "/api/v1/live/sessions", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		Sessions []map[string]any `json:"sessions"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Len(t, body.Sessions, 2)
	got, ok := body.Sessions[0]["work"].(map[string]any)
	require.True(t, ok, "work: %v", body.Sessions[0]["work"])
	assert.Equal(t, "dark-mode", got["branch"])
	assert.Equal(t, []any{map[string]any{
		"path": "/work/alpha", "name": "alpha", "branch": "dark-mode",
		"own_files": []any{"theme.go", "theme_test.go"}, "other_files": float64(0), "other_paths": []any{},
	}}, got["changes"].([]any)[:1])
	pr := got["prs"].([]any)[0].(map[string]any)
	assert.Equal(t, false, pr["ready_to_merge"])
	assert.Equal(t, []any{map[string]any{"kind": "failing_checks", "count": float64(2), "blocking": true}}, pr["fixes"])
	assert.NotContains(t, body.Sessions[1], "work", "work not read yet is left out")
}
