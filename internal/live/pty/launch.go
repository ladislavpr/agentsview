package pty

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"go.kenn.io/agentsview/internal/live"
)

// resumeGrace is how long a resumed session counts as running: the live
// scan needs a few seconds to see the new claude process, and two processes
// would write one transcript.
const resumeGrace = 30 * time.Second

var (
	// ErrInvalidSessionID reports an ID that is not a Claude Code session
	// ID, the only kind `claude --resume` takes.
	ErrInvalidSessionID = errors.New("not a Claude Code session ID")
	// ErrRunning reports a session that runs, or was resumed moments ago.
	ErrRunning = errors.New("the session is running; focus its terminal instead")
	// ErrNoTranscript reports a session Claude Code keeps no transcript of.
	ErrNoTranscript = errors.New("no Claude Code transcript of this session")
	// ErrUnknownFolder reports a transcript that records no folder of its
	// own project.
	ErrUnknownFolder = errors.New("the transcript does not say which folder the session ran in")
	// ErrFolderNotPlain reports a folder that is not an absolute path or
	// holds control or invisible formatting characters.
	ErrFolderNotPlain = errors.New("the folder is not a plain absolute path")
	// ErrFolderGone reports a session folder that no longer exists.
	ErrFolderGone = errors.New("the session's folder no longer exists")
)

// sessionUUID is a Claude Code session ID as Claude Code writes it.
var sessionUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// IsSessionID reports whether id is a Claude Code session ID.
func IsSessionID(id string) bool {
	return sessionUUID.MatchString(id)
}

// Sessions gives the current live snapshot; *live.Monitor is one.
type Sessions interface {
	Snapshot(ctx context.Context) (live.Snapshot, error)
}

// opener opens terminals; *Host is one.
type opener interface {
	Open(ctx context.Context, req OpenRequest) (Info, error)
}

// Launcher starts Claude Code in built-in terminals: a new session in a
// folder, or a past session resumed in the folder its transcript belongs
// to. It builds every command itself from a validated session ID or
// folder; nothing a client sends is run.
type Launcher struct {
	terminals opener
	claudeDir string
	sessions  Sessions
	now       func() time.Time

	mu     sync.Mutex
	recent map[string]time.Time
}

// NewLauncher returns a Launcher that opens terminals on host, finds
// transcripts under claudeDir/projects, and asks sessions what runs.
func NewLauncher(host *Host, claudeDir string, sessions Sessions) *Launcher {
	return &Launcher{
		terminals: host,
		claudeDir: claudeDir,
		sessions:  sessions,
		now:       time.Now,
		recent:    map[string]time.Time{},
	}
}

// ResumeOptions are the flags a resume may add.
type ResumeOptions struct {
	SkipPermissions bool
	// ForkSession resumes into a new session; the original may be
	// running.
	ForkSession bool
}

// Resume runs `claude --resume <id>` in a new terminal, in the folder the
// session's transcript belongs to. It refuses a session that runs or was
// resumed in the last 30 seconds, unless it forks the session.
func (l *Launcher) Resume(ctx context.Context, sessionID string, opts ResumeOptions) (Info, error) {
	if !IsSessionID(sessionID) {
		return Info{}, ErrInvalidSessionID
	}
	if !opts.ForkSession {
		if !l.reserve(sessionID) {
			return Info{}, ErrRunning
		}
		info, err := l.resume(ctx, sessionID, opts)
		if err != nil {
			l.release(sessionID)
		}
		return info, err
	}
	return l.resume(ctx, sessionID, opts)
}

func (l *Launcher) resume(ctx context.Context, sessionID string, opts ResumeOptions) (Info, error) {
	if !opts.ForkSession {
		running, err := l.running(ctx, sessionID)
		if err != nil {
			return Info{}, err
		}
		if running {
			return Info{}, ErrRunning
		}
	}
	dir, err := LocateTranscriptFolder(filepath.Join(l.claudeDir, "projects"), sessionID)
	if err != nil {
		return Info{}, err
	}
	command := "claude --resume " + sessionID
	if opts.SkipPermissions {
		command += " --dangerously-skip-permissions"
	}
	if opts.ForkSession {
		command += " --fork-session"
	}
	return l.terminals.Open(ctx, OpenRequest{Command: command, Cwd: dir, Title: filepath.Base(dir)})
}

// Start runs a new Claude Code session in a new terminal in cwd.
func (l *Launcher) Start(ctx context.Context, cwd string) (Info, error) {
	if !plainPath(cwd) {
		return Info{}, ErrFolderNotPlain
	}
	return l.terminals.Open(ctx, OpenRequest{Command: "claude", Cwd: cwd, Title: filepath.Base(cwd)})
}

// reserve marks a session as being resumed, unless it was resumed within
// resumeGrace.
func (l *Launcher) reserve(sessionID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for id, at := range l.recent {
		if now.Sub(at) > resumeGrace {
			delete(l.recent, id)
		}
	}
	if _, ok := l.recent[sessionID]; ok {
		return false
	}
	l.recent[sessionID] = now
	return true
}

func (l *Launcher) release(sessionID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.recent, sessionID)
}

func (l *Launcher) running(ctx context.Context, sessionID string) (bool, error) {
	snap, err := l.sessions.Snapshot(ctx)
	if err != nil {
		return false, fmt.Errorf("pty: live sessions: %w", err)
	}
	for _, s := range snap.Sessions {
		if s.ID == sessionID && s.Status != live.StatusFinished {
			return true, nil
		}
	}
	return false, nil
}

// LocateTranscriptFolder returns the folder `claude --resume <id>` must run
// in. Claude Code looks for the transcript under
// <projectsDir>/<the folder, encoded>/, and moves it there when a session
// enters a worktree. So: find the newest transcript of the session, then
// the last folder it recorded whose encoding names its directory.
func LocateTranscriptFolder(projectsDir, sessionID string) (string, error) {
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		return "", ErrNoTranscript
	}
	var project, path string
	var newest time.Time
	for _, e := range entries {
		candidate := filepath.Join(projectsDir, e.Name(), sessionID+".jsonl")
		info, err := os.Stat(candidate)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if path == "" || info.ModTime().After(newest) {
			project, path, newest = e.Name(), candidate, info.ModTime()
		}
	}
	if path == "" {
		return "", ErrNoTranscript
	}
	dir, err := lastRecordedCwd(path, project)
	if err != nil {
		return "", err
	}
	if dir == "" {
		return "", ErrUnknownFolder
	}
	// The folder goes into a terminal and the UI: an absolute path, with no
	// control characters and no invisible format or line-separator
	// characters, which could fake or hide text.
	if !plainPath(dir) {
		return "", ErrFolderNotPlain
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return "", fmt.Errorf("%w: %s", ErrFolderGone, dir)
	}
	return dir, nil
}

var (
	cwdField   = []byte(`"cwd":`)
	cwdPattern = regexp.MustCompile(`"cwd":("(?:[^"\\]|\\.)*")`)
)

// lastRecordedCwd returns the last "cwd" the transcript records whose
// project folder name is project, reading one line at a time.
func lastRecordedCwd(path, project string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", ErrNoTranscript
	}
	defer f.Close()
	r := bufio.NewReader(f)
	found := ""
	for {
		line, err := r.ReadBytes('\n')
		if bytes.Contains(line, cwdField) {
			for _, m := range cwdPattern.FindAllSubmatch(line, -1) {
				var cwd string
				if json.Unmarshal(m[1], &cwd) != nil {
					continue
				}
				if live.ProjectDirName(cwd) == project {
					found = cwd
				}
			}
		}
		if errors.Is(err, io.EOF) {
			return found, nil
		}
		if err != nil {
			return "", fmt.Errorf("pty: read transcript: %w", err)
		}
	}
}

// plainPath reports whether dir is an absolute path of valid UTF-8 without
// control, format, or line and paragraph separator characters.
func plainPath(dir string) bool {
	if !filepath.IsAbs(dir) || !utf8.ValidString(dir) {
		return false
	}
	for _, r := range dir {
		if unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) {
			return false
		}
	}
	return true
}
