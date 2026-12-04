// Package livecfg reads and writes the Live view's server settings: the
// [live] table of agentsview's config.toml. agentsview's own config loader
// ignores the table, and its settings writer keeps it, so this package
// decodes it itself.
package livecfg

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/BurntSushi/toml"
)

// TableName is the config.toml table these settings live in.
const TableName = "live"

// Terminals new sessions can open in: the app's built-in terminal, iTerm2,
// Terminal (macOS), or a detached tmux session the user attaches to later.
var Terminals = []string{"builtin", "iterm", "terminal-app", "tmux"}

// DefaultTerminal is where new sessions open unless the settings say
// otherwise.
const DefaultTerminal = "builtin"

var (
	// ErrInvalidTerminal reports a default terminal outside Terminals.
	ErrInvalidTerminal = errors.New("default_terminal must be builtin, iterm, terminal-app or tmux")
	// ErrInvalidFolder reports a folder that is neither absolute nor
	// under "~", or holds control characters.
	ErrInvalidFolder = errors.New("folders must be absolute paths or start with ~/")
	// ErrInvalidPrompt reports a create_pr_prompt holding a control
	// character other than whitespace: typed into a terminal, it would act
	// as a key.
	ErrInvalidPrompt = errors.New("create_pr_prompt must not contain control characters")
)

// Settings are the Live view's server settings.
type Settings struct {
	RepoRoots       []string `toml:"repo_roots" json:"repo_roots" doc:"Folders holding your git repositories (\"~\" is your home folder). New sessions start in repositories directly inside them or one level deeper; none configured means no repositories to pick from."`
	WorktreeDir     string   `toml:"worktree_dir" json:"worktree_dir" doc:"Folder new branch worktrees go in; empty puts each next to its repository as <repo>-<branch>"`
	DefaultTerminal string   `toml:"default_terminal" json:"default_terminal" enum:"builtin,iterm,terminal-app,tmux" doc:"Where new sessions open: the built-in terminal, iTerm2, Terminal, or a detached tmux session"`
	Summaries       bool     `toml:"summaries" json:"summaries" doc:"Allow session summaries, which run claude -p on a small model and spend tokens"`
	CreatePRPrompt  string   `toml:"create_pr_prompt" json:"create_pr_prompt" doc:"What the open_pr next action types into a session, such as a slash command (/create-pr); empty types the built-in request to push the branch and open a pull request. Line breaks become spaces."`
	// AskBeforeAgentResume is true unless the table sets it false: only an
	// explicit false resumes without asking.
	AskBeforeAgentResume bool `toml:"ask_before_agent_resume" json:"ask_before_agent_resume" doc:"Ask in the app before an agent (the MCP server's resume_session tool) resumes a past session; false resumes without asking"`
}

// Defaults are the settings without a [live] table: no repository
// folders, the built-in terminal, summaries off, agent resumes asked.
func Defaults() Settings {
	return Settings{RepoRoots: []string{}, DefaultTerminal: DefaultTerminal, AskBeforeAgentResume: true}
}

// Path is config.toml in agentsview's data directory.
func Path(dataDir string) string {
	return filepath.Join(dataDir, "config.toml")
}

// Read returns the settings in the config file at path, with defaults for
// what it leaves out, and the [live] table as it is, so a write keeps keys
// this package does not know. A missing file is the defaults.
func Read(path string) (Settings, map[string]any, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Defaults(), map[string]any{}, nil
	}
	if err != nil {
		return Defaults(), nil, fmt.Errorf("livecfg: reading config: %w", err)
	}
	var typed struct {
		Live Settings `toml:"live"`
	}
	// Decoding keeps what the table leaves out: the defaults.
	typed.Live = Defaults()
	if _, err := toml.Decode(string(data), &typed); err != nil {
		return Defaults(), nil, fmt.Errorf("livecfg: the [live] table: %w", err)
	}
	var raw struct {
		Live map[string]any `toml:"live"`
	}
	if _, err := toml.Decode(string(data), &raw); err != nil {
		return Defaults(), nil, fmt.Errorf("livecfg: the [live] table: %w", err)
	}
	s := typed.Live
	if s.RepoRoots == nil {
		s.RepoRoots = []string{}
	}
	if s.DefaultTerminal == "" {
		s.DefaultTerminal = DefaultTerminal
	}
	if err := s.Validate(); err != nil {
		return Defaults(), nil, err
	}
	if raw.Live == nil {
		raw.Live = map[string]any{}
	}
	return s, raw.Live, nil
}

// Normalize trims the folders and the create-PR prompt, and drops empty
// folders.
func (s Settings) Normalize() Settings {
	roots := []string{}
	for _, root := range s.RepoRoots {
		if root = strings.TrimSpace(root); root != "" && !slices.Contains(roots, root) {
			roots = append(roots, root)
		}
	}
	s.RepoRoots = roots
	s.WorktreeDir = strings.TrimSpace(s.WorktreeDir)
	s.CreatePRPrompt = strings.TrimSpace(s.CreatePRPrompt)
	return s
}

// Validate checks the default terminal, that every folder is absolute or
// under "~", and that the create-PR prompt holds no control character but
// whitespace.
func (s Settings) Validate() error {
	if !slices.Contains(Terminals, s.DefaultTerminal) {
		return ErrInvalidTerminal
	}
	for _, root := range s.RepoRoots {
		if !validFolder(root) {
			return ErrInvalidFolder
		}
	}
	if s.WorktreeDir != "" && !validFolder(s.WorktreeDir) {
		return ErrInvalidFolder
	}
	if strings.ContainsFunc(s.CreatePRPrompt, func(r rune) bool { return unicode.IsControl(r) && !lineSpace(r) }) {
		return ErrInvalidPrompt
	}
	return nil
}

// lineSpace reports the control characters the next action collapses into
// a space when it types the create-PR prompt (the regexp class \s).
func lineSpace(r rune) bool {
	return r == '\t' || r == '\n' || r == '\f' || r == '\r'
}

func validFolder(path string) bool {
	if strings.ContainsFunc(path, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return false
	}
	return path == "~" || strings.HasPrefix(path, "~/") || filepath.IsAbs(path)
}

// Table returns the [live] table to write: existing with these settings'
// keys replaced. An empty worktree_dir or create_pr_prompt is left out.
func (s Settings) Table(existing map[string]any) map[string]any {
	table := maps.Clone(existing)
	if table == nil {
		table = map[string]any{}
	}
	table["repo_roots"] = slices.Clone(s.RepoRoots)
	table["default_terminal"] = s.DefaultTerminal
	table["summaries"] = s.Summaries
	table["ask_before_agent_resume"] = s.AskBeforeAgentResume
	if s.WorktreeDir == "" {
		delete(table, "worktree_dir")
	} else {
		table["worktree_dir"] = s.WorktreeDir
	}
	if s.CreatePRPrompt == "" {
		delete(table, "create_pr_prompt")
	} else {
		table["create_pr_prompt"] = s.CreatePRPrompt
	}
	return table
}
