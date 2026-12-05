package server

import (
	"encoding/json/v2"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/live/legacy"
	"go.kenn.io/agentsview/internal/live/lifecycle"
	"go.kenn.io/agentsview/internal/live/livecfg"
)

const importPath = "/api/v1/live/import-legacy"

// importFixture is a server whose earlier app's folder is a temporary one
// holding config and meta, when not empty.
func importFixture(t *testing.T, config, meta string) (*syncRouteFixture, string) {
	t.Helper()
	f := newLiveFixture(t, &liveTestSource{})
	dir := t.TempDir()
	if config != "" {
		require.NoError(t, os.WriteFile(filepath.Join(dir, legacy.ConfigFile), []byte(config), 0o600))
	}
	if meta != "" {
		require.NoError(t, os.WriteFile(filepath.Join(dir, legacy.MetaFile), []byte(meta), 0o600))
	}
	f.srv.liveLegacyDir = dir
	return f, dir
}

func decodeImport(t *testing.T, body []byte) liveImportResponse {
	t.Helper()
	var got liveImportResponse
	require.NoError(t, json.Unmarshal(body, &got))
	return got
}

func TestLiveImportLegacy(t *testing.T) {
	code := t.TempDir()
	const kept, added = "aaaaaaaa-0000-4000-8000-000000000001", "bbbbbbbb-0000-4000-8000-000000000002"
	config := `{"codeDirectories":["` + code + `"],"terminalApp":"tmux","createPrPrompt":"/ship","notifications":false,"editor":"vim"}`
	meta := `{"` + kept + `":{"title":"Earlier title"},"` + added + `":{"title":"Dark mode","description":"Theme toggle"}}`
	f, dir := importFixture(t, config, meta)
	_, err := f.srv.liveLifecycle.meta.Set(t.Context(), kept, lifecycle.MetaUpdate{Title: new("Mine")})
	require.NoError(t, err)
	configPath := livecfg.Path(f.dir)
	before := map[string][]byte{}
	for _, name := range []string{legacy.ConfigFile, legacy.MetaFile} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, err)
		before[name] = data
	}

	rec := serveJSON(t, f.handler, http.MethodGet, importPath, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	preview := decodeImport(t, rec.Body.Bytes())
	_, err = os.Stat(configPath)
	assert.ErrorIs(t, err, os.ErrNotExist, "a preview writes no settings")
	all, err := f.srv.liveLifecycle.meta.All(t.Context())
	require.NoError(t, err)
	assert.NotContains(t, all, added, "a preview writes no overrides")

	rec = serveJSON(t, f.handler, http.MethodPost, importPath, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got := decodeImport(t, rec.Body.Bytes())
	assert.Equal(t, preview, got, "the preview tells what the import does")
	assert.True(t, got.Available)
	assert.Equal(t, liveImported{Settings: []string{"create_pr_prompt", "default_terminal"}, Titles: 1}, got.Imported)
	assert.Equal(t, []legacy.Skip{
		{Key: "codeDirectories", Reason: legacy.ReasonNotCarriedOver},
		{Key: "editor", Reason: legacy.ReasonNotCarriedOver},
		{Key: legacy.MetaFile, Reason: legacy.ReasonAlreadySet, Count: 1},
	}, got.Skipped)
	assert.Equal(t, legacy.BrowserPrefs{Notifications: new(false)}, got.BrowserPrefs)

	saved, _, err := livecfg.Read(configPath)
	require.NoError(t, err)
	assert.Equal(t, livecfg.Settings{AskForFolder: true, DefaultTerminal: "tmux", CreatePRPrompt: "/ship", AskBeforeAgentResume: true}, saved)
	_, served := f.srv.liveLifecycle.current()
	assert.Equal(t, saved, served, "the server uses the imported settings at once")
	all, err = f.srv.liveLifecycle.meta.All(t.Context())
	require.NoError(t, err)
	assert.Equal(t, lifecycle.Meta{Title: "Mine"}, all[kept], "the session's own title wins")
	assert.Equal(t, lifecycle.Meta{Title: "Dark mode", Description: "Theme toggle"}, all[added])

	for name, data := range before {
		after, err := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, err)
		assert.Equal(t, data, after, "the earlier app's %s stays as it was", name)
	}

	rec = serveJSON(t, f.handler, http.MethodPost, importPath, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	again := decodeImport(t, rec.Body.Bytes())
	assert.Equal(t, liveImported{Settings: []string{}, Titles: 0}, again.Imported, "a second import adds nothing")
	assert.Equal(t, []legacy.Skip{
		{Key: "codeDirectories", Reason: legacy.ReasonNotCarriedOver},
		{Key: "editor", Reason: legacy.ReasonNotCarriedOver},
		{Key: legacy.MetaFile, Reason: legacy.ReasonAlreadySet, Count: 2},
	}, again.Skipped, "settings it already holds are no change")
}

func TestLiveImportLegacyWithoutTheEarlierApp(t *testing.T) {
	f, dir := importFixture(t, "", "")
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		rec := serveJSON(t, f.handler, method, importPath, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.JSONEq(t, `{"available":false,"imported":{"settings":[],"titles":0},"skipped":[],"browser_prefs":{}}`, rec.Body.String())
	}
	_, err := os.Stat(livecfg.Path(f.dir))
	assert.ErrorIs(t, err, os.ErrNotExist)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries, "nothing is written to the earlier app's folder")
}

func TestLiveImportLegacyRefusesAnUnreadableMetaFile(t *testing.T) {
	f, _ := importFixture(t, `{"terminalApp":"tmux"}`, "")
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "live-meta.json"), []byte("{not json"), 0o600))

	rec := serveJSON(t, f.handler, http.MethodPost, importPath, nil)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	_, err := os.Stat(livecfg.Path(f.dir))
	assert.ErrorIs(t, err, os.ErrNotExist, "no settings are written either")
}
