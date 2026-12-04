//go:build !darwin && !windows

package server

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/live/livecfg"
)

func TestLiveCreateSessionInTerminalAppUnsupported(t *testing.T) {
	f := newLiveFixture(t, &liveTestSource{})
	w := newLifecycleWorld()
	root, repo := testRepo(t, w)
	useLifecycle(t, f.srv, w, livecfg.Settings{RepoRoots: []string{root}, DefaultTerminal: "terminal-app"}, nil)

	rec := serveJSON(t, f.handler, http.MethodPost, "/api/v1/live/sessions", map[string]any{"repo": repo})
	require.Equal(t, http.StatusNotImplemented, rec.Code, rec.Body.String())
	assert.Empty(t, w.commands("osascript"))
}
