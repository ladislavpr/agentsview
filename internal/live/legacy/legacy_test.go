package legacy

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/live/lifecycle"
	"go.kenn.io/agentsview/internal/live/livecfg"
)

const (
	idA = "aaaaaaaa-0000-4000-8000-000000000001"
	idB = "bbbbbbbb-0000-4000-8000-000000000002"
)

// legacyDir writes the earlier app's files; an empty content leaves a
// file out.
func legacyDir(t *testing.T, config, meta string) string {
	t.Helper()
	dir := t.TempDir()
	if config != "" {
		require.NoError(t, os.WriteFile(filepath.Join(dir, ConfigFile), []byte(config), 0o600))
	}
	if meta != "" {
		require.NoError(t, os.WriteFile(filepath.Join(dir, MetaFile), []byte(meta), 0o600))
	}
	return dir
}

func TestReadMissingFiles(t *testing.T) {
	f := Read(filepath.Join(t.TempDir(), "nothing here"))
	assert.False(t, f.Found)
	p := f.Plan(livecfg.Defaults(), map[string]any{})
	assert.Equal(t, livecfg.Defaults(), p.Settings)
	assert.Empty(t, p.Changed)
	assert.Empty(t, p.Skipped)
	assert.Empty(t, p.Meta)
}

func TestPlanMapsTheEarlierSettings(t *testing.T) {
	config := `{
  "codeDirectories": ["/Users/me/code", " /Users/me/work ", "", "relative/path"],
  "terminalApp": "iterm",
  "createPrPrompt": " /create-pr ",
  "askBeforeAgentResume": false,
  "notifications": false,
  "notificationSound": false,
  "alwaysNotify": true,
  "showKeyboardHints": false,
  "staleThresholdMinutes": 45,
  "editor": "cursor",
  "agentsviewToken": "secret"
}`
	f := Read(legacyDir(t, config, ""))
	require.True(t, f.Found)
	current := livecfg.Defaults()
	current.RepoRoots = []string{"/Users/me/code", "~/src"}

	p := f.Plan(current, map[string]any{"repo_roots": []any{"/Users/me/code", "~/src"}})

	assert.Equal(t, livecfg.Settings{
		RepoRoots:       []string{"/Users/me/code", "~/src", "/Users/me/work"},
		DefaultTerminal: "iterm",
		CreatePRPrompt:  "/create-pr",
	}, p.Settings)
	assert.Equal(t, []string{"ask_before_agent_resume", "repo_roots", "create_pr_prompt", "default_terminal"}, p.Changed)
	assert.Equal(t, []Skip{
		{Key: "agentsviewToken", Reason: ReasonNotCarriedOver},
		{Key: "codeDirectories", Reason: ReasonInvalid},
		{Key: "editor", Reason: ReasonNotCarriedOver},
	}, p.Skipped)
	assert.Equal(t, BrowserPrefs{
		Notifications: new(false), NotificationSound: new(false), AlwaysNotify: new(true),
		ShowKeyboardHints: new(false), StaleThresholdMinutes: new(45),
	}, p.Browser)
	assert.Equal(t, []string{"/Users/me/code", "~/src"}, current.RepoRoots, "the current settings are left as they were")
}

func TestPlanSkips(t *testing.T) {
	tests := []struct {
		name        string
		config      string
		table       map[string]any
		wantChanged []string
		wantSkipped []Skip
	}{
		{
			name:        "a terminal new sessions cannot open in",
			config:      `{"terminalApp": "ghostty"}`,
			wantSkipped: []Skip{{Key: "terminalApp", Reason: ReasonUnsupportedTerminal}},
		},
		{
			name:        "the built-in terminal is already the default",
			config:      `{"terminalApp": "builtin", "askBeforeAgentResume": true}`,
			wantSkipped: nil,
		},
		{
			name:        "values the Live settings set win",
			config:      `{"terminalApp": "iterm", "createPrPrompt": "/pr", "askBeforeAgentResume": false}`,
			table:       map[string]any{"default_terminal": "builtin", "create_pr_prompt": "/mine", "ask_before_agent_resume": true},
			wantSkipped: []Skip{{Key: "askBeforeAgentResume", Reason: ReasonAlreadySet}, {Key: "createPrPrompt", Reason: ReasonAlreadySet}, {Key: "terminalApp", Reason: ReasonAlreadySet}},
		},
		{
			name:        "the earlier app's default create-PR prompt",
			config:      `{"createPrPrompt": "Please commit all your changes with a descriptive commit message, push the branch to origin, and create a pull request. Include a clear title and description of what changed and why."}`,
			wantSkipped: []Skip{{Key: "createPrPrompt", Reason: ReasonDefault}},
		},
		{
			name:        "a create-PR prompt with an escape",
			config:      `{"createPrPrompt": "/pr\u001b[A"}`,
			wantSkipped: []Skip{{Key: "createPrPrompt", Reason: ReasonInvalid}},
		},
		{
			name: "values of the wrong type",
			config: `{"codeDirectories": "/Users/me/code", "terminalApp": 3, "askBeforeAgentResume": "no",
				"notifications": "yes", "staleThresholdMinutes": 0}`,
			wantSkipped: []Skip{
				{Key: "askBeforeAgentResume", Reason: ReasonInvalid}, {Key: "codeDirectories", Reason: ReasonInvalid},
				{Key: "notifications", Reason: ReasonInvalid}, {Key: "staleThresholdMinutes", Reason: ReasonInvalid},
				{Key: "terminalApp", Reason: ReasonInvalid},
			},
		},
		{
			name:        "tmux",
			config:      `{"terminalApp": "tmux"}`,
			wantChanged: []string{"default_terminal"},
		},
		{
			name: "the earlier app's defaults, as it saved them",
			config: `{"terminalApp": "terminal-app", "terminalUseTmux": false, "askBeforeAgentResume": true,
				"notifications": true, "notificationSound": true, "alwaysNotify": false, "showKeyboardHints": true,
				"staleThresholdMinutes": 90}`,
			wantSkipped: []Skip{
				{Key: "alwaysNotify", Reason: ReasonDefault}, {Key: "notificationSound", Reason: ReasonDefault},
				{Key: "notifications", Reason: ReasonDefault}, {Key: "showKeyboardHints", Reason: ReasonDefault},
				{Key: "staleThresholdMinutes", Reason: ReasonDefault}, {Key: "terminalApp", Reason: ReasonDefault},
				{Key: "terminalUseTmux", Reason: ReasonDefault},
			},
		},
		{
			name:        "sessions in tmux open in tmux, whatever the terminal app",
			config:      `{"terminalApp": "iterm", "terminalUseTmux": true}`,
			wantChanged: []string{"default_terminal"},
			wantSkipped: []Skip{{Key: "terminalApp", Reason: ReasonNotCarriedOver}},
		},
		{
			name:        "tmux where the Live settings set a terminal",
			config:      `{"terminalApp": "terminal-app", "terminalUseTmux": true}`,
			table:       map[string]any{"default_terminal": "iterm"},
			wantSkipped: []Skip{{Key: "terminalApp", Reason: ReasonNotCarriedOver}, {Key: "terminalUseTmux", Reason: ReasonAlreadySet}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			table := tt.table
			if table == nil {
				table = map[string]any{}
			}
			p := Read(legacyDir(t, tt.config, "")).Plan(livecfg.Defaults(), table)
			assert.Equal(t, tt.wantChanged, p.Changed)
			assert.Equal(t, tt.wantSkipped, p.Skipped)
			assert.Equal(t, BrowserPrefs{}, p.Browser)
		})
	}
}

func TestPlanTakesTheOverrides(t *testing.T) {
	meta := `{
  "` + idA + `": {"title": "Login form", "description": "Fix the focus ring"},
  "` + idB + `": {"title": 7},
  "pid-12": {"title": "no session ID"}
}`
	p := Read(legacyDir(t, "", meta)).Plan(livecfg.Defaults(), map[string]any{})
	assert.Equal(t, map[string]lifecycle.Meta{
		idA:      {Title: "Login form", Description: "Fix the focus ring"},
		"pid-12": {Title: "no session ID"},
	}, p.Meta, "the meta store checks the IDs")

	p.MetaSkipped(lifecycle.MetaImport{Added: 1, Existing: 2, Invalid: 1, Full: 0})
	assert.Equal(t, []Skip{
		{Key: MetaFile, Reason: ReasonAlreadySet, Count: 2},
		{Key: MetaFile, Reason: ReasonInvalid, Count: 2},
	}, p.Skipped)
}

func TestReadUnreadableFiles(t *testing.T) {
	for _, tt := range []struct{ name, config, meta string }{
		{"not JSON", `{"terminalApp":`, `{"` + idA + `":`},
		{"not an object", `["terminalApp"]`, `null`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := Read(legacyDir(t, tt.config, tt.meta))
			assert.True(t, f.Found, "there is something, if not usable")
			p := f.Plan(livecfg.Defaults(), map[string]any{})
			assert.Equal(t, livecfg.Defaults(), p.Settings)
			assert.Empty(t, p.Meta)
			assert.Equal(t, []Skip{{Key: ConfigFile, Reason: ReasonUnreadable}, {Key: MetaFile, Reason: ReasonUnreadable}}, p.Skipped)
		})
	}
}

func TestReadLeavesTheFilesAlone(t *testing.T) {
	config := `{"terminalApp": "iterm", "codeDirectories": ["/Users/me/code"]}`
	meta := `{"` + idA + `": {"title": "Login form"}}`
	dir := legacyDir(t, config, meta)
	before := map[string]os.FileInfo{}
	for _, name := range []string{ConfigFile, MetaFile} {
		info, err := os.Stat(filepath.Join(dir, name))
		require.NoError(t, err)
		before[name] = info
	}

	Read(dir).Plan(livecfg.Defaults(), map[string]any{})

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, 2, "nothing is added to the folder")
	for name, want := range map[string]string{ConfigFile: config, MetaFile: meta} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, err)
		assert.Equal(t, want, string(data))
		info, err := os.Stat(filepath.Join(dir, name))
		require.NoError(t, err)
		assert.Equal(t, before[name].ModTime(), info.ModTime())
		assert.Equal(t, before[name].Mode(), info.Mode())
	}
}
