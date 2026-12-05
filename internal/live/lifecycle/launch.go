package lifecycle

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"go.kenn.io/agentsview/internal/shellquote"
)

var (
	// ErrInvalidTerminal reports a terminal choice other than builtin or
	// app.
	ErrInvalidTerminal = errors.New("terminal must be builtin or app")
	// ErrBaseWithoutBranch reports a base branch given without a branch.
	ErrBaseWithoutBranch = errors.New("a base branch needs a branch")
	// ErrNoLauncher reports a Service without a Launcher.
	ErrNoLauncher = errors.New("no terminal launcher is configured")
)

const (
	// TerminalBuiltin opens the session in the app's built-in terminal.
	TerminalBuiltin = "builtin"
	// TerminalApp opens it in the user's configured terminal app.
	TerminalApp = "app"
)

// LaunchPlan is a command for a new terminal tab. The server built every
// part of it; nothing in it came from a client unchecked.
type LaunchPlan struct {
	// Terminal is TerminalBuiltin or TerminalApp.
	Terminal string `json:"terminal"`
	// App names the terminal app when Terminal is TerminalApp; the
	// launcher checks it.
	App string `json:"app,omitempty"`
	// Cwd is the folder to start in: an absolute path to a directory.
	Cwd string `json:"cwd"`
	// Argv is the program and its arguments.
	Argv []string `json:"argv"`
	// Title names the tab.
	Title string `json:"title"`
}

// ShellCommand returns Argv as one POSIX shell command line, each word
// quoted, for terminals that take a command string (the built-in
// terminal runs `$SHELL -l -i -c <command>`).
func (p LaunchPlan) ShellCommand() string {
	words := make([]string, len(p.Argv))
	for i, arg := range p.Argv {
		words[i] = shellquote.POSIX(arg)
	}
	return strings.Join(words, " ")
}

// Launched tells what a Launcher opened.
type Launched struct {
	// TerminalID is the built-in terminal's ID, when it opened one.
	TerminalID string `json:"terminal_id,omitempty"`
}

// Launcher opens a terminal tab that runs a plan: the built-in terminal
// (*pty.Host through a small adapter) or the configured terminal app. The
// wiring phase implements it.
type Launcher interface {
	Launch(ctx context.Context, plan LaunchPlan) (Launched, error)
}

// CreateRequest asks for a new session.
type CreateRequest struct {
	// Folder is the folder to start in: an absolute path or one under
	// "~".
	Folder string `json:"folder"`
	// Branch, when set, runs the session in the branch's worktree next
	// to the git repository Folder is in, created when missing.
	Branch string `json:"branch,omitempty"`
	// BaseBranch is what a new branch starts from; HEAD when empty.
	BaseBranch string `json:"base_branch,omitempty"`
	// Terminal is TerminalBuiltin or TerminalApp.
	Terminal string `json:"terminal"`
	// App names the terminal app when Terminal is TerminalApp; it is
	// passed on to the launcher.
	App string `json:"app,omitempty"`
	// Tmux runs claude inside tmux, in the tmux session named after the
	// folder, or after the repository for a branch.
	Tmux bool `json:"tmux,omitempty"`
}

// Created tells where a new session started.
type Created struct {
	// Path is the folder claude runs in.
	Path string `json:"path"`
	// WorktreeCreated reports that the branch's worktree was created
	// now rather than reused.
	WorktreeCreated bool `json:"worktree_created"`
	// TmuxSession is the tmux session claude runs in, when in tmux.
	TmuxSession string `json:"tmux_session,omitempty"`
	// TmuxWindow reports that claude went into a new window of a tmux
	// session that was already running: no terminal tab was opened.
	TmuxWindow bool `json:"tmux_window"`
	// TerminalID is the built-in terminal's ID, when one was opened.
	TerminalID string `json:"terminal_id,omitempty"`
}

// tmuxNameFor names a folder's tmux session after the folder; other
// characters become '_' (tmux itself turns '.' and ':' into '_').
func tmuxNameFor(repo string) string {
	name := []byte(filepath.Base(repo))
	for i, c := range name {
		if !isAlnum(c) && c != '-' {
			name[i] = '_'
		}
	}
	if len(name) > 64 {
		name = name[:64]
	}
	if len(name) == 0 {
		return "claude"
	}
	return string(name)
}

// tmuxSessionFor names the tmux session of folder, and reports whether it
// runs. It is named after the folder; when a session of that name runs in
// a folder owns does not accept (src and app are common names), the name
// takes a suffix from the folder's path. A session runs in the folder it
// was started in: owns accepts the folder and, for a repository, the
// worktrees branch sessions started in.
func (s *Service) tmuxSessionFor(ctx context.Context, folder string, owns func(path string) bool) (name string, running bool) {
	base := tmuxNameFor(folder)
	sum := sha256.Sum256([]byte(canonical(folder)))
	for _, name = range []string{base, base + "-" + hex.EncodeToString(sum[:3])} {
		// "=" matches the name exactly, not as a prefix; ":" makes it a
		// session, not a window or pane of the current one.
		out, err := s.output(ctx, commandTimeout, s.tmuxBin, "display-message", "-p", "-t", "="+name+":", "#{session_path}")
		if err != nil {
			// No such session.
			return name, false
		}
		if owns(strings.TrimSpace(string(out))) {
			return name, true
		}
	}
	// The suffixed name runs elsewhere too: a window there still starts in
	// folder.
	return name, true
}

// validTerminal reports whether terminal is TerminalBuiltin without an app
// or TerminalApp.
func validTerminal(terminal, app string) bool {
	return terminal == TerminalBuiltin && app == "" || terminal == TerminalApp
}

// claudeArgv is the command a new session runs; the user's shell finds
// claude on its PATH.
var claudeArgv = []string{"claude"}

// Create starts a new Claude Code session in a folder: in the branch's
// worktree of the folder's repository when a branch is given, else in the
// folder itself. Every check runs before anything is created.
func (s *Service) Create(ctx context.Context, req CreateRequest) (Created, error) {
	if !validTerminal(req.Terminal, req.App) {
		return Created{}, ErrInvalidTerminal
	}
	if req.Branch != "" && !ValidBranchName(req.Branch) {
		return Created{}, ErrInvalidBranch
	}
	if req.BaseBranch != "" {
		if req.Branch == "" {
			return Created{}, ErrBaseWithoutBranch
		}
		if !ValidBranchName(req.BaseBranch) {
			return Created{}, ErrInvalidBranch
		}
	}
	if s.launcher == nil {
		return Created{}, ErrNoLauncher
	}
	folder, err := s.resolveFolder(req.Folder)
	if err != nil {
		return Created{}, err
	}
	// The tmux session is the folder's, or the repository's for a branch.
	tmuxOf := folder
	owns := func(path string) bool { return samePath(path, folder) }
	created := Created{Path: folder}
	var repo string
	if req.Branch != "" {
		if repo, err = s.repoTop(ctx, folder); err != nil {
			return Created{}, err
		}
		tmuxOf = repo
		owns = func(path string) bool { return samePath(path, repo) || s.isWorktreeOf(path, repo) }
		folder = s.worktreePath(repo, req.Branch)
		// Checked before git makes the worktree, which would stay.
		if !plainPath(folder) {
			return Created{}, ErrFolderNotPlain
		}
	}
	// Cleanup waits while a session starts in its worktree, and refuses
	// for a minute after: the new claude shows in the live scan only
	// once it registered.
	done, err := s.records.take(ctx, canonical(folder))
	if err != nil {
		return Created{}, err
	}
	defer done()
	if req.Branch != "" {
		path, fresh, err := s.ensureWorktree(ctx, repo, req.Branch, req.BaseBranch)
		if err != nil {
			return Created{}, err
		}
		created.Path, created.WorktreeCreated = path, fresh
	}
	if !plainPath(created.Path) {
		return Created{}, ErrFolderNotPlain
	}

	plan := LaunchPlan{
		Terminal: req.Terminal,
		App:      req.App,
		Cwd:      created.Path,
		Argv:     slices.Clone(claudeArgv),
		Title:    filepath.Base(created.Path),
	}
	if req.Tmux {
		// The folder's tmux session: a running one gets a new window.
		// "=" matches the session name exactly, not as a prefix.
		name, running := s.tmuxSessionFor(ctx, tmuxOf, owns)
		created.TmuxSession = name
		if running {
			// tmux 3.0 and later run a command given as several
			// arguments directly, without a shell.
			args := append([]string{"new-window", "-t", "=" + name + ":", "-c", created.Path}, claudeArgv...)
			if _, err := s.output(ctx, commandTimeout, s.tmuxBin, args...); err != nil {
				return Created{}, fmt.Errorf("lifecycle: tmux new-window: %w", err)
			}
			created.TmuxWindow = true
			s.records.started(canonical(created.Path))
			return created, nil
		}
		plan.Argv = append([]string{s.tmuxBin, "new-session", "-s", name, "-c", created.Path}, claudeArgv...)
	}
	launched, err := s.launcher.Launch(ctx, plan)
	if err != nil {
		return Created{}, fmt.Errorf("lifecycle: open terminal: %w", err)
	}
	created.TerminalID = launched.TerminalID
	s.records.started(canonical(created.Path))
	return created, nil
}
