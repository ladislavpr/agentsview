package livecfg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func TestRead(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    Settings
		wantRaw map[string]any
	}{
		{
			name: "full table among others",
			content: `port = 8080

[live]
default_folder = "~/code/shop"
ask_for_folder = false
repo_roots = ["~/code"]
worktree_dir = "~/worktrees"
default_terminal = "iterm"
summaries = true
create_pr_prompt = "/create-pr"
notifications = false

[terminal]
mode = "auto"
`,
			want: Settings{
				DefaultFolder: "~/code/shop", WorktreeDir: "~/worktrees",
				DefaultTerminal: "iterm", Summaries: true, CreatePRPrompt: "/create-pr", AskBeforeAgentResume: true,
			},
			wantRaw: map[string]any{
				"default_folder": "~/code/shop", "ask_for_folder": false, "repo_roots": []any{"~/code"},
				"worktree_dir":     "~/worktrees",
				"default_terminal": "iterm", "summaries": true, "create_pr_prompt": "/create-pr",
				"notifications": false,
			},
		},
		{
			name:    "no table",
			content: "port = 8080\n",
			want:    Defaults(),
			wantRaw: map[string]any{},
		},
		{
			name:    "partial table",
			content: "[live]\nsummaries = true\n",
			want:    Settings{AskForFolder: true, DefaultTerminal: "builtin", Summaries: true, AskBeforeAgentResume: true},
			wantRaw: map[string]any{"summaries": true},
		},
		{
			name:    "agent resumes without asking",
			content: "[live]\nask_before_agent_resume = false\n",
			want:    Settings{AskForFolder: true, DefaultTerminal: "builtin"},
			wantRaw: map[string]any{"ask_before_agent_resume": false},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, raw, err := Read(writeConfig(t, tt.content))
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantRaw, raw)
		})
	}
}

func TestReadMissingFile(t *testing.T) {
	got, raw, err := Read(filepath.Join(t.TempDir(), "config.toml"))
	require.NoError(t, err)
	assert.Equal(t, Defaults(), got)
	assert.Empty(t, raw)
}

func TestReadRejects(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    error
	}{
		{"unknown terminal", "[live]\ndefault_terminal = \"xterm\"\n", ErrInvalidTerminal},
		{"relative default folder", "[live]\ndefault_folder = \"code\"\n", ErrInvalidFolder},
		{"relative worktree folder", "[live]\nworktree_dir = \"wt\"\n", ErrInvalidFolder},
		{"escape in the create-PR prompt", "[live]\ncreate_pr_prompt = \"/create-pr\\u001b[A\"\n", ErrInvalidPrompt},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _, err := Read(writeConfig(t, tt.content))
			require.ErrorIs(t, err, tt.want)
			assert.Equal(t, Defaults(), got)
		})
	}

	t.Run("wrong type", func(t *testing.T) {
		got, _, err := Read(writeConfig(t, "[live]\nsummaries = \"yes\"\n"))
		require.Error(t, err)
		assert.Equal(t, Defaults(), got)
	})
}

func TestValidateFolders(t *testing.T) {
	for _, ok := range []string{"~", "~/code", "/srv/repos"} {
		assert.NoError(t, Settings{DefaultFolder: ok, DefaultTerminal: "tmux"}.Validate(), ok)
	}
	for _, bad := range []string{"code", "~other/code", "/srv/re\npos", "./code"} {
		assert.ErrorIs(t, Settings{DefaultFolder: bad, DefaultTerminal: "tmux"}.Validate(), ErrInvalidFolder, bad)
	}
}

func TestValidateCreatePRPrompt(t *testing.T) {
	for _, ok := range []string{"", "/create-pr", "Open a pull request.\nUse the template.\tThanks"} {
		assert.NoError(t, Settings{DefaultTerminal: "builtin", CreatePRPrompt: ok}.Validate(), ok)
	}
	for _, bad := range []string{"/create-pr\x1b", "a\x03b", "a\u0085b"} {
		assert.ErrorIs(t, Settings{DefaultTerminal: "builtin", CreatePRPrompt: bad}.Validate(), ErrInvalidPrompt, bad)
	}
}

func TestNormalize(t *testing.T) {
	got := Settings{
		DefaultFolder: " ~/code ", WorktreeDir: "  ", CreatePRPrompt: "\n /create-pr \n",
	}.Normalize()
	assert.Equal(t, "~/code", got.DefaultFolder)
	assert.Empty(t, got.WorktreeDir)
	assert.Equal(t, "/create-pr", got.CreatePRPrompt)
}

func TestNormalizeAsksWithoutADefaultFolder(t *testing.T) {
	assert.True(t, Settings{DefaultFolder: "  "}.Normalize().AskForFolder)
	assert.False(t, Settings{DefaultFolder: "~/code"}.Normalize().AskForFolder)
}

func TestTableKeepsUnknownKeys(t *testing.T) {
	existing := map[string]any{
		"notifications": false, "worktree_dir": "~/old", "summaries": true, "create_pr_prompt": "/old",
		"repo_roots": []any{"~/code"}, "default_folder": "~/old",
	}
	s := Settings{AskForFolder: true, DefaultTerminal: "tmux"}

	got := s.Table(existing)

	assert.Equal(t, map[string]any{
		"notifications":           false,
		"ask_for_folder":          true,
		"default_terminal":        "tmux",
		"summaries":               false,
		"ask_before_agent_resume": false,
	}, got)
	assert.Equal(t, "~/old", existing["worktree_dir"], "the table read is left as it was")
}

func TestTableRoundTripsTheCreatePRPrompt(t *testing.T) {
	s := Settings{DefaultFolder: "~/code", DefaultTerminal: "builtin", CreatePRPrompt: "/create-pr"}
	table := s.Table(nil)
	assert.Equal(t, "/create-pr", table["create_pr_prompt"])

	var b strings.Builder
	require.NoError(t, toml.NewEncoder(&b).Encode(map[string]any{TableName: table}))
	got, _, err := Read(writeConfig(t, b.String()))
	require.NoError(t, err)
	assert.Equal(t, s, got)
}
