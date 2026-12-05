// Package lifecycle starts, ends and cleans up Claude Code sessions, and
// keeps what the user adds to them: summaries and title overrides.
//
// It starts a session in a folder the user picks, or in a sibling
// worktree for a new branch, and plans the `claude` command a terminal
// runs there; it ends a session's process and closes its tab,
// removes a worktree the app created along with its branch, opens a tab on
// a detached tmux session, summarizes a session with a tool-less `claude -p`
// run, and stores title and description overrides.
//
// Sessions are looked up by ID in the live snapshot: process IDs,
// transcript paths and working directories come from discovery, never from
// a client. Every command is built here and run without a shell; git, ps and
// tmux go through an injected runner with a timeout, and opening or closing
// terminals goes through interfaces the server implements. Nothing here logs
// prompts, paths or transcript content.
package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.kenn.io/agentsview/internal/live"
	"go.kenn.io/agentsview/internal/live/gitsafe"
)

var (
	// ErrNotFound reports an ID no session in the live snapshot has.
	ErrNotFound = errors.New("no running session has this ID")
	// ErrEnded reports a session whose claude process has ended.
	ErrEnded = errors.New("the session has ended")
	// ErrNotClaude reports a process that is not (or no longer) claude.
	ErrNotClaude = errors.New("the process is not a claude process")
	// ErrBranchCheckedOut reports a branch another worktree has checked
	// out: git checks a branch out in one worktree at a time.
	ErrBranchCheckedOut = errors.New("the branch is checked out in another worktree")
	// ErrSubmodules reports a worktree git will not remove because it
	// holds submodules.
	ErrSubmodules = errors.New("git cannot remove a worktree that holds submodules; remove it yourself")
)

const (
	// commandTimeout bounds each ps, tmux and quick git call.
	commandTimeout = 5 * time.Second
	// worktreeTimeout bounds `git worktree add` and `git worktree
	// remove`, which write a whole checkout.
	worktreeTimeout = 30 * time.Second
)

// Sessions gives the current live snapshot; *live.Monitor is one.
type Sessions interface {
	Snapshot(ctx context.Context) (live.Snapshot, error)
}

// Config configures a Service.
type Config struct {
	// WorktreeBase, when set, is where new worktrees go instead of next
	// to their repository ("~" is the home folder).
	WorktreeBase string
	// Home is the home folder "~" expands to; os.UserHomeDir when empty.
	Home string

	// Sessions is where sessions are looked up: a recent snapshot, such
	// as the live monitor's, which may be seconds old.
	Sessions Sessions
	// Fresh scans the running sessions now, for the last check before a
	// worktree is removed; Sessions when nil.
	Fresh Sessions
	// Run runs git, ps and tmux; the real executables when nil.
	Run live.Runner
	// GitBin and TmuxBin name the executables; "git" and the first tmux
	// found (Homebrew first) when empty.
	GitBin  string
	TmuxBin string

	// Launcher opens terminals.
	Launcher Launcher
	// Closer closes a session's tab or pane; tabs stay open when nil.
	Closer TerminalCloser
	// Processes checks that a process is claude; ps when nil.
	Processes ProcessChecker
	// Signal signals processes; os.Process.Signal when nil.
	Signal Signaller

	// Summarizer summarizes sessions; summaries fail with
	// ErrSummariesOff when nil. Meta keeps the title and description
	// overrides. Both keep state, so the caller owns them once and passes
	// the same ones to every Service it builds.
	Summarizer *Summarizer
	Meta       *MetaStore
	// Worktrees records the worktrees Create makes, which alone Cleanup
	// removes, and gives each worktree's Create and Cleanup turns; kept in
	// memory when nil. State like Meta: one per data dir.
	Worktrees *WorktreeRecords
}

// Service is the façade the server calls.
type Service struct {
	sessions Sessions
	fresh    Sessions
	run      live.Runner
	gitBin   string
	tmuxBin  string
	// worktreeBase is Config.WorktreeBase, "~" expanded; empty when
	// unset.
	worktreeBase string
	home         string
	launcher     Launcher
	closer       TerminalCloser
	ender        *processEnder
	summaries    *Summarizer
	meta         *MetaStore
	records      *WorktreeRecords
}

// New returns a Service. A worktree base that is not absolute after "~"
// expansion is an error.
func New(cfg Config) (*Service, error) {
	home := cfg.Home
	if home == "" {
		var err error
		if home, err = os.UserHomeDir(); err != nil {
			return nil, fmt.Errorf("lifecycle: home folder: %w", err)
		}
	}
	var worktreeBase string
	if base := strings.TrimSpace(cfg.WorktreeBase); base != "" {
		expanded := ExpandHome(base, home)
		if !filepath.IsAbs(expanded) {
			return nil, fmt.Errorf("lifecycle: worktree folder %q is not an absolute path", base)
		}
		worktreeBase = filepath.Clean(expanded)
	}
	run := cfg.Run
	if run == nil {
		run = execRunner
	}
	gitBin := cfg.GitBin
	if gitBin == "" {
		gitBin = "git"
	}
	tmuxBin := cfg.TmuxBin
	if tmuxBin == "" {
		tmuxBin = defaultTmuxBin()
	}
	processes := cfg.Processes
	if processes == nil {
		processes = psChecker{run: run}
	}
	signal := cfg.Signal
	if signal == nil {
		signal = osSignaller{}
	}
	fresh := cfg.Fresh
	if fresh == nil {
		fresh = cfg.Sessions
	}
	records := cfg.Worktrees
	if records == nil {
		records = NewWorktreeRecords("")
	}
	summaries := cfg.Summarizer
	if summaries == nil {
		summaries = NewSummarizer(nil)
	}
	return &Service{
		sessions:     cfg.Sessions,
		fresh:        fresh,
		run:          run,
		gitBin:       gitBin,
		tmuxBin:      tmuxBin,
		worktreeBase: worktreeBase,
		home:         home,
		launcher:     cfg.Launcher,
		closer:       cfg.Closer,
		ender:        newProcessEnder(processes, signal),
		summaries:    summaries,
		meta:         cfg.Meta,
		records:      records,
	}, nil
}

// Meta returns the title and description overrides; nil when the Service
// keeps none.
func (s *Service) Meta() *MetaStore { return s.meta }

// lookup finds a session in the live snapshot.
func (s *Service) lookup(ctx context.Context, id string) (live.Session, error) {
	snap, err := s.sessions.Snapshot(ctx)
	if err != nil {
		return live.Session{}, fmt.Errorf("lifecycle: live sessions: %w", err)
	}
	for _, sess := range snap.Sessions {
		if sess.ID == id {
			return sess, nil
		}
	}
	return live.Session{}, ErrNotFound
}

// output runs a command bounded by timeout.
func (s *Service) output(ctx context.Context, timeout time.Duration, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return s.run(ctx, name, args...)
}

// git runs git in dir, with gitsafe.Args: the folder is a session's, and
// its repo config is not trusted. A failure the user can fix
// (gitUserErrors) is that error; any other names the git subcommand only,
// since the arguments and git's message hold paths.
func (s *Service) git(ctx context.Context, timeout time.Duration, dir string, args ...string) ([]byte, error) {
	full := append(append(slices.Clone(gitsafe.Args), "-C", dir), args...)
	out, err := s.output(ctx, timeout, s.gitBin, full...)
	if err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			if known := gitUserError(string(exit.Stderr)); known != nil {
				return out, known
			}
		}
		return out, fmt.Errorf("lifecycle: git %s: %w", subcommand(args), err)
	}
	return out, nil
}

// subcommand names the git command args run, past the `-c <key=value>`
// options before it.
func subcommand(args []string) string {
	for len(args) > 1 && args[0] == "-c" {
		args = args[2:]
	}
	if len(args) == 0 {
		return ""
	}
	return args[0]
}

// gitUserErrors map what git prints for failures the user can fix to
// errors that say so without git's paths.
var gitUserErrors = []struct {
	marker string
	err    error
}{
	// git 2.42 and later; earlier ones said "is already checked out at".
	{"is already used by worktree at", ErrBranchCheckedOut},
	{"is already checked out at", ErrBranchCheckedOut},
	{"working trees containing submodules cannot be moved or removed", ErrSubmodules},
}

// gitUserError returns the error for git's standard error output, nil for
// a failure no entry of gitUserErrors names.
func gitUserError(stderr string) error {
	for _, known := range gitUserErrors {
		if strings.Contains(stderr, known.marker) {
			return known.err
		}
	}
	return nil
}

// tmuxCandidates are checked before PATH: a server started from the Dock or
// a launch agent does not see the Homebrew directories on PATH.
var tmuxCandidates = []string{"/opt/homebrew/bin/tmux", "/usr/local/bin/tmux"}

func defaultTmuxBin() string {
	for _, candidate := range tmuxCandidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return "tmux"
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
