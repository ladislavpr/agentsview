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
)

// Settings are the Live view's server settings.
type Settings struct {
	RepoRoots       []string `toml:"repo_roots" json:"repo_roots" doc:"Folders holding your git repositories (\"~\" is your home folder). New sessions start in repositories directly inside them or one level deeper; none configured means no repositories to pick from."`
	WorktreeDir     string   `toml:"worktree_dir" json:"worktree_dir" doc:"Folder new branch worktrees go in; empty puts each next to its repository as <repo>-<branch>"`
	DefaultTerminal string   `toml:"default_terminal" json:"default_terminal" enum:"builtin,iterm,terminal-app,tmux" doc:"Where new sessions open: the built-in terminal, iTerm2, Terminal, or a detached tmux session"`
	Summaries       bool     `toml:"summaries" json:"summaries" doc:"Allow session summaries, which run claude -p on a small model and spend tokens"`
}

// Defaults are the settings without a [live] table: no repository
// folders, the built-in terminal, summaries off.
func Defaults() Settings {
	return Settings{RepoRoots: []string{}, DefaultTerminal: DefaultTerminal}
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

// Normalize trims the folders and drops empty ones.
func (s Settings) Normalize() Settings {
	roots := []string{}
	for _, root := range s.RepoRoots {
		if root = strings.TrimSpace(root); root != "" && !slices.Contains(roots, root) {
			roots = append(roots, root)
		}
	}
	s.RepoRoots = roots
	s.WorktreeDir = strings.TrimSpace(s.WorktreeDir)
	return s
}

// Validate checks the default terminal and that every folder is absolute
// or under "~".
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
	return nil
}

func validFolder(path string) bool {
	if strings.ContainsFunc(path, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return false
	}
	return path == "~" || strings.HasPrefix(path, "~/") || filepath.IsAbs(path)
}

// Table returns the [live] table to write: existing with these settings'
// keys replaced. An empty worktree_dir is left out.
func (s Settings) Table(existing map[string]any) map[string]any {
	table := maps.Clone(existing)
	if table == nil {
		table = map[string]any{}
	}
	table["repo_roots"] = slices.Clone(s.RepoRoots)
	table["default_terminal"] = s.DefaultTerminal
	table["summaries"] = s.Summaries
	if s.WorktreeDir == "" {
		delete(table, "worktree_dir")
	} else {
		table["worktree_dir"] = s.WorktreeDir
	}
	return table
}
