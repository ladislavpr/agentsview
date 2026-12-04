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
repo_roots = ["~/code", "/srv/repos"]
worktree_dir = "~/worktrees"
default_terminal = "iterm"
summaries = true
create_pr_prompt = "/create-pr"
notifications = false

[terminal]
mode = "auto"
`,
			want: Settings{
				RepoRoots: []string{"~/code", "/srv/repos"}, WorktreeDir: "~/worktrees",
				DefaultTerminal: "iterm", Summaries: true, CreatePRPrompt: "/create-pr", AskBeforeAgentResume: true,
			},
			wantRaw: map[string]any{
				"repo_roots": []any{"~/code", "/srv/repos"}, "worktree_dir": "~/worktrees",
				"default_terminal": "iterm", "summaries": true, "create_pr_prompt": "/create-pr",
				"notifications": false,
			},
		},
		{
			name:    "no table",
			content: "port = 8080\n",
			want:    Settings{RepoRoots: []string{}, DefaultTerminal: "builtin", AskBeforeAgentResume: true},
			wantRaw: map[string]any{},
		},
		{
			name:    "partial table",
			content: "[live]\nsummaries = true\n",
			want:    Settings{RepoRoots: []string{}, DefaultTerminal: "builtin", Summaries: true, AskBeforeAgentResume: true},
			wantRaw: map[string]any{"summaries": true},
		},
		{
			name:    "agent resumes without asking",
			content: "[live]\nask_before_agent_resume = false\n",
			want:    Settings{RepoRoots: []string{}, DefaultTerminal: "builtin"},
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
	assert.Equal(t, Settings{RepoRoots: []string{}, DefaultTerminal: "builtin", AskBeforeAgentResume: true}, got)
	assert.Empty(t, raw)
}

func TestReadRejects(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    error
	}{
		{"unknown terminal", "[live]\ndefault_terminal = \"xterm\"\n", ErrInvalidTerminal},
		{"relative root", "[live]\nrepo_roots = [\"code\"]\n", ErrInvalidFolder},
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
		assert.NoError(t, Settings{RepoRoots: []string{ok}, DefaultTerminal: "tmux"}.Validate(), ok)
	}
	for _, bad := range []string{"code", "~other/code", "/srv/re\npos", "./code"} {
		assert.ErrorIs(t, Settings{RepoRoots: []string{bad}, DefaultTerminal: "tmux"}.Validate(), ErrInvalidFolder, bad)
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
		RepoRoots: []string{" ~/code ", "", "~/code", "/srv"}, WorktreeDir: "  ", CreatePRPrompt: "\n /create-pr \n",
	}.Normalize()
	assert.Equal(t, []string{"~/code", "/srv"}, got.RepoRoots)
	assert.Empty(t, got.WorktreeDir)
	assert.Equal(t, "/create-pr", got.CreatePRPrompt)
}

func TestTableKeepsUnknownKeys(t *testing.T) {
	existing := map[string]any{"notifications": false, "worktree_dir": "~/old", "summaries": true, "create_pr_prompt": "/old"}
	s := Settings{RepoRoots: []string{"~/code"}, DefaultTerminal: "tmux"}

	got := s.Table(existing)

	assert.Equal(t, map[string]any{
		"notifications":           false,
		"repo_roots":              []string{"~/code"},
		"default_terminal":        "tmux",
		"summaries":               false,
		"ask_before_agent_resume": false,
	}, got)
	assert.Equal(t, "~/old", existing["worktree_dir"], "the table read is left as it was")
}

func TestTableRoundTripsTheCreatePRPrompt(t *testing.T) {
	s := Settings{RepoRoots: []string{}, DefaultTerminal: "builtin", CreatePRPrompt: "/create-pr"}
	table := s.Table(nil)
	assert.Equal(t, "/create-pr", table["create_pr_prompt"])

	var b strings.Builder
	require.NoError(t, toml.NewEncoder(&b).Encode(map[string]any{TableName: table}))
	got, _, err := Read(writeConfig(t, b.String()))
	require.NoError(t, err)
	assert.Equal(t, s, got)
}
