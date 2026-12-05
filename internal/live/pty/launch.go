package pty

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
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
	// ErrFolderChanged reports a session whose transcript names another
	// folder than the one the caller expected, as the user allowed.
	ErrFolderChanged = errors.New("the session's folder changed since the user allowed the resume; ask again")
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
	IsRunning(id string) bool
}

// LauncherConfig configures a Launcher.
type LauncherConfig struct {
	// Host runs the terminals.
	Host *Host
	// ClaudeDir is Claude Code's configuration directory; transcripts are
	// under ClaudeDir/projects.
	ClaudeDir string
	// Binary is the Claude Code executable the terminals run; "claude",
	// found on the shell's PATH, when empty.
	Binary string
	// Sessions tells what runs.
	Sessions Sessions
	// Records, when set, keeps each resumed session for the next start.
	Records *Records
}

// Launcher starts Claude Code in built-in terminals: a new session in a
// folder, or a past session resumed in the folder its transcript belongs
// to. It builds every command itself from a validated session ID or
// folder; nothing a client sends is run.
type Launcher struct {
	terminals opener
	claudeDir string
	binary    string
	sessions  Sessions
	records   *Records
	now       func() time.Time

	mu     sync.Mutex
	recent map[string]reservation
}

// reservation marks a session being resumed, or resumed at, in the
// terminal named once it opened.
type reservation struct {
	at       time.Time
	terminal string
}

// NewLauncher returns a Launcher.
func NewLauncher(cfg LauncherConfig) *Launcher {
	return &Launcher{
		terminals: cfg.Host,
		claudeDir: cfg.ClaudeDir,
		binary:    cfg.Binary,
		sessions:  cfg.Sessions,
		records:   cfg.Records,
		now:       time.Now,
		recent:    map[string]reservation{},
	}
}

// ResumeOptions are the flags a resume may add.
type ResumeOptions struct {
	SkipPermissions bool
	// ForkSession resumes into a new session; the original may be
	// running.
	ForkSession bool
	// Folder, when set, is the folder the caller expects the session to
	// resume in, as Folder returned it: a resume that would run elsewhere
	// is refused with ErrFolderChanged.
	Folder string
}

// Launch is a terminal the launcher opened and the command it runs.
type Launch struct {
	Info
	// Command is the command the terminal's shell runs, in Info.Cwd.
	Command string
}

// Resume runs `claude --resume <id>` in a new terminal, in the folder the
// session's transcript belongs to. It refuses a session that runs or was
// resumed in the last 30 seconds, while its terminal runs, unless it forks
// the session.
func (l *Launcher) Resume(ctx context.Context, sessionID string, opts ResumeOptions) (Launch, error) {
	if !IsSessionID(sessionID) {
		return Launch{}, ErrInvalidSessionID
	}
	if opts.ForkSession {
		return l.resume(ctx, sessionID, opts)
	}
	if !l.reserve(sessionID) {
		return Launch{}, ErrRunning
	}
	launch, err := l.resume(ctx, sessionID, opts)
	if err != nil {
		l.release(sessionID, "")
		return launch, err
	}
	l.mu.Lock()
	if r, ok := l.recent[sessionID]; ok {
		r.terminal = launch.ID
		l.recent[sessionID] = r
	}
	l.mu.Unlock()
	if !l.terminals.IsRunning(launch.ID) {
		// It ended before the terminal was noted: Ended came too early.
		l.release(sessionID, launch.ID)
	}
	return launch, nil
}

// Hold reserves a session for a resume that something other than the
// launcher starts, such as a terminal app: a session that runs, or was
// resumed in the last 30 seconds, is refused with ErrRunning, and later
// resumes are refused for 30 seconds. release drops the reservation, for
// a resume that did not start. A session the live scan cannot be read for
// is held all the same.
func (l *Launcher) Hold(ctx context.Context, sessionID string) (release func(), err error) {
	if !IsSessionID(sessionID) {
		return nil, ErrInvalidSessionID
	}
	if !l.reserve(sessionID) {
		return nil, ErrRunning
	}
	release = func() { l.release(sessionID, "") }
	if running, err := l.running(ctx, sessionID); err == nil && running {
		release()
		return nil, ErrRunning
	}
	return release, nil
}

// Folder returns the folder Resume would run the session in and when the
// session's transcript last changed, or the error a resume would refuse
// with now, without resuming anything.
func (l *Launcher) Folder(ctx context.Context, sessionID string) (string, time.Time, error) {
	if !IsSessionID(sessionID) {
		return "", time.Time{}, ErrInvalidSessionID
	}
	l.mu.Lock()
	r, reserved := l.recent[sessionID]
	l.mu.Unlock()
	if reserved && l.now().Sub(r.at) <= resumeGrace {
		return "", time.Time{}, ErrRunning
	}
	running, err := l.running(ctx, sessionID)
	if err != nil {
		return "", time.Time{}, err
	}
	if running {
		return "", time.Time{}, ErrRunning
	}
	return locateTranscript(filepath.Join(l.claudeDir, "projects"), sessionID)
}

// ResumeElsewhere resumes a session as Resume does, but in a terminal that
// open opens with the folder and the command's words: a terminal app's tab
// or a detached tmux session. folder is the folder the caller expects, as
// Folder returned it; a session that would resume elsewhere is refused
// with ErrFolderChanged. Nothing tells when that terminal ends, so the
// session counts as running for the full 30 seconds. It returns the folder
// the session resumed in.
func (l *Launcher) ResumeElsewhere(
	ctx context.Context, sessionID, folder string,
	open func(ctx context.Context, cwd string, argv []string) error,
) (string, error) {
	if !IsSessionID(sessionID) {
		return "", ErrInvalidSessionID
	}
	if !l.reserve(sessionID) {
		return "", ErrRunning
	}
	dir, err := l.resumeElsewhere(ctx, sessionID, folder, open)
	if err != nil {
		l.release(sessionID, "")
		return "", err
	}
	return dir, nil
}

func (l *Launcher) resumeElsewhere(
	ctx context.Context, sessionID, folder string,
	open func(ctx context.Context, cwd string, argv []string) error,
) (string, error) {
	running, err := l.running(ctx, sessionID)
	if err != nil {
		return "", err
	}
	if running {
		return "", ErrRunning
	}
	dir, err := LocateTranscriptFolder(filepath.Join(l.claudeDir, "projects"), sessionID)
	if err != nil {
		return "", err
	}
	if dir != folder {
		return "", ErrFolderChanged
	}
	if err := open(ctx, dir, []string{l.bin(), "--resume", sessionID}); err != nil {
		return "", err
	}
	return dir, nil
}

func (l *Launcher) resume(ctx context.Context, sessionID string, opts ResumeOptions) (Launch, error) {
	if !opts.ForkSession {
		running, err := l.running(ctx, sessionID)
		if err != nil {
			return Launch{}, err
		}
		if running {
			return Launch{}, ErrRunning
		}
	}
	dir, err := LocateTranscriptFolder(filepath.Join(l.claudeDir, "projects"), sessionID)
	if err != nil {
		return Launch{}, err
	}
	if opts.Folder != "" && dir != opts.Folder {
		return Launch{}, ErrFolderChanged
	}
	args := []string{"--resume", sessionID}
	if opts.SkipPermissions {
		args = append(args, "--dangerously-skip-permissions")
	}
	if opts.ForkSession {
		args = append(args, "--fork-session")
	}
	command := l.command(args...)
	info, err := l.terminals.Open(ctx, OpenRequest{Command: command, Cwd: dir, Title: filepath.Base(dir)})
	if err != nil {
		return Launch{}, err
	}
	rec := Record{SessionID: sessionID, SkipPermissions: opts.SkipPermissions}
	if opts.ForkSession {
		// The fork's own ID is not known yet; the live scan names it.
		rec.SessionID = ""
	}
	l.records.Opened(info.ID, rec)
	return Launch{Info: info, Command: command}, nil
}

// Start runs a new Claude Code session in a new terminal in cwd.
func (l *Launcher) Start(ctx context.Context, cwd string) (Launch, error) {
	if !plainPath(cwd) {
		return Launch{}, ErrFolderNotPlain
	}
	command := l.command()
	info, err := l.terminals.Open(ctx, OpenRequest{Command: command, Cwd: cwd, Title: filepath.Base(cwd)})
	if err != nil {
		return Launch{}, err
	}
	return Launch{Info: info, Command: command}, nil
}

// Ended lets a session resumed in the terminal id be resumed again at once:
// the terminal ended, so nothing runs it.
func (l *Launcher) Ended(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for sessionID, r := range l.recent {
		if r.terminal == id {
			delete(l.recent, sessionID)
		}
	}
}

// command is the Claude Code command line with args, the binary quoted for
// the shell.
func (l *Launcher) command(args ...string) string {
	return strings.Join(append([]string{shellWord(l.bin())}, args...), " ")
}

// bin is the Claude Code executable: the configured one, else claude.
func (l *Launcher) bin() string {
	if bin := strings.TrimSpace(l.binary); bin != "" {
		return bin
	}
	return "claude"
}

// shellWord quotes s as one shell word, unless it is plainly one already.
func shellWord(s string) string {
	plain := s != "" && s[0] != '-'
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+:@%", r)) {
			plain = false
			break
		}
	}
	if plain {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// reserve marks a session as being resumed, unless it was resumed within
// resumeGrace and its terminal has not ended since.
func (l *Launcher) reserve(sessionID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for id, r := range l.recent {
		if now.Sub(r.at) > resumeGrace {
			delete(l.recent, id)
		}
	}
	if _, ok := l.recent[sessionID]; ok {
		return false
	}
	l.recent[sessionID] = reservation{at: now}
	return true
}

// release drops a session's reservation if it is still the one of terminal
// (empty: not opened yet).
func (l *Launcher) release(sessionID, terminal string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r, ok := l.recent[sessionID]; ok && r.terminal == terminal {
		delete(l.recent, sessionID)
	}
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
// the last folder it recorded whose encoding names its directory and that
// still exists.
func LocateTranscriptFolder(projectsDir, sessionID string) (string, error) {
	dir, _, err := locateTranscript(projectsDir, sessionID)
	return dir, err
}

// locateTranscript is LocateTranscriptFolder, with the newest transcript's
// modification time.
func locateTranscript(projectsDir, sessionID string) (string, time.Time, error) {
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		return "", time.Time{}, ErrNoTranscript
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
		return "", time.Time{}, ErrNoTranscript
	}
	dir, err := lastRecordedCwd(path, project)
	if err != nil {
		return "", time.Time{}, err
	}
	if dir == "" {
		return "", time.Time{}, ErrUnknownFolder
	}
	// The folder goes into a terminal and the UI: an absolute path, with no
	// control characters and no invisible format or line-separator
	// characters, which could fake or hide text.
	if !plainPath(dir) {
		return "", time.Time{}, ErrFolderNotPlain
	}
	if !isDir(dir) {
		return "", time.Time{}, fmt.Errorf("%w: %s", ErrFolderGone, dir)
	}
	return dir, newest, nil
}

const (
	// transcriptChunk is how much of a transcript is read at a time, from
	// the end back.
	transcriptChunk = 64 << 10
	// maxCwdField bounds a "cwd" field, quotes and escapes included; one
	// that crosses a chunk boundary is found whole if it is shorter.
	maxCwdField = 16 << 10
	// shortenedProjectName is the length Claude Code cuts a longer folder
	// name to before it appends a hash of the whole path.
	shortenedProjectName = 200
)

var cwdPattern = regexp.MustCompile(`"cwd":("(?:[^"\\]|\\.)*")`)

// lastRecordedCwd returns the newest "cwd" the transcript records that
// names its project folder, project, and is a directory; the newest that
// names it when none is a directory any more, so the caller reports which
// folder is gone. A cwd whose encoding is the folder name exactly is
// preferred over one that only matches the part of a long name Claude Code
// kept. It reads the transcript from the end back, a chunk at a time, so a
// long transcript costs no more memory than a short one.
func lastRecordedCwd(path, project string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", ErrNoTranscript
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("pty: read transcript: %w", err)
	}
	var newestExact, newestShortened, shortened string
	buf := make([]byte, transcriptChunk+maxCwdField)
	// tail is the start of the region read before: the bytes after the
	// current chunk, so a field across the boundary is seen whole.
	var tail []byte
	for end := st.Size(); end > 0; {
		start := max(0, end-transcriptChunk)
		n := int(end - start)
		if _, err := f.ReadAt(buf[:n], start); err != nil && !errors.Is(err, io.EOF) {
			return "", fmt.Errorf("pty: read transcript: %w", err)
		}
		copy(buf[n:], tail)
		window := buf[:n+len(tail)]
		matches := cwdPattern.FindAllSubmatchIndex(window, -1)
		for i := len(matches) - 1; i >= 0; i-- {
			m := matches[i]
			if m[0] >= n {
				// It starts in the tail: seen with the chunk before.
				continue
			}
			var cwd string
			if json.Unmarshal(window[m[2]:m[3]], &cwd) != nil {
				continue
			}
			switch name := live.ProjectDirName(cwd); {
			case name == project:
				if isDir(cwd) {
					return cwd, nil
				}
				if newestExact == "" {
					newestExact = cwd
				}
			case len(project) > shortenedProjectName && len(name) > shortenedProjectName &&
				name[:shortenedProjectName] == project[:shortenedProjectName]:
				if shortened == "" && isDir(cwd) {
					shortened = cwd
				}
				if newestShortened == "" {
					newestShortened = cwd
				}
			}
		}
		tail = append(tail[:0], window[:min(len(window), maxCwdField)]...)
		end = start
	}
	switch {
	case shortened != "":
		return shortened, nil
	case newestExact != "":
		return newestExact, nil
	default:
		return newestShortened, nil
	}
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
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
