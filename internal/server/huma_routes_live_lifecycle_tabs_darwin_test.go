package server

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/live/lifecycle"
	"go.kenn.io/agentsview/internal/live/livecfg"
)

func TestLiveCreateSessionInITerm(t *testing.T) {
	f := newLiveFixture(t, &liveTestSource{})
	w := newLifecycleWorld()
	root, repo := testRepo(t, w)
	useLifecycle(t, f.srv, w, livecfg.Settings{RepoRoots: []string{root}, DefaultTerminal: "builtin"}, nil)

	rec := serveJSON(t, f.handler, http.MethodPost, "/api/v1/live/sessions", map[string]any{"repo": repo, "terminal": "iterm"})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	assert.Equal(t, lifecycle.Created{Path: repo}, decodeBody[lifecycle.Created](t, rec.Body.Bytes()))
	scripts := w.commands("osascript")
	require.Len(t, scripts, 1)
	assert.Contains(t, scripts[0], `write text "cd `+repo+` && claude"`)
	assert.Empty(t, f.srv.builtin.host.List())
}
