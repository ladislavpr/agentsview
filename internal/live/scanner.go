package live

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// commandTimeout bounds each ps, lsof and tmux call.
	commandTimeout = 5 * time.Second
	// placementInterval is how often the scanner asks tmux again where the
	// sessions show; a new session is placed right away.
	placementInterval = 30 * time.Second
)

// Runner runs a command and returns its standard output. On failure it
// returns whatever output the command printed along with the error: lsof
// exits with 1 when one of the requested processes has exited but still
// prints the others.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// ScannerConfig configures a Scanner.
type ScannerConfig struct {
	// ClaudeDir is Claude Code's configuration directory, which holds
	// projects/ (transcripts) and sessions/ (the session registry).
	ClaudeDir string
	// Run runs ps, lsof and tmux.
	Run Runner
	// TmuxBin is the tmux executable; "tmux" when empty.
	TmuxBin string
	// StaleAfter is how long a transcript may stay unchanged before its
	// session counts as stale; DefaultStaleAfter when zero.
	StaleAfter time.Duration
	// Now returns the current time; time.Now when nil.
	Now func() time.Time
	// Builtin, when set, names the built-in terminal a tty belongs to: a
	// session shown there gets terminal app TerminalAppBuiltin.
	Builtin BuiltinTerminals
	// Own, when set, lists claude processes the server runs itself (the
	// `claude -p` runs that write summaries): they are left out.
	Own OwnProcesses
}

// OwnProcesses lists the claude processes the server runs itself;
// *lifecycle.ExecPrintRunner is one.
type OwnProcesses interface {
	Running() []int
}

// BuiltinTerminals finds the server's built-in terminals by tty;
// *pty.Host is one.
type BuiltinTerminals interface {
	// TerminalByTTY returns the ID of the running built-in terminal on
	// tty.
	TerminalByTTY(tty string) (string, bool)
}

// Scanner takes snapshots of the running Claude Code sessions. It keeps
// per-transcript results between scans and re-reads a transcript only when
// its size or modification time changed. A Scanner is safe for concurrent
// use, though scans are serialized.
type Scanner struct {
	cfg ScannerConfig

	mu          sync.Mutex
	transcripts map[string]cachedTranscript
	// titles remembers the last AI and /rename titles per session: only the
	// tail is read, and a long run of tool calls can push the title lines
	// out of it.
	titles     map[string]rememberedTitles
	placedAt   time.Time
	placedPIDs map[int]bool
	placements map[int]placement
}

type cachedTranscript struct {
	size  int64
	mtime time.Time
	facts transcriptFacts
}

type rememberedTitles struct {
	ai, custom string
}

// NewScanner returns a Scanner.
func NewScanner(cfg ScannerConfig) *Scanner {
	if cfg.TmuxBin == "" {
		cfg.TmuxBin = "tmux"
	}
	if cfg.StaleAfter <= 0 {
		cfg.StaleAfter = DefaultStaleAfter
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Scanner{
		cfg:         cfg,
		transcripts: map[string]cachedTranscript{},
		titles:      map[string]rememberedTitles{},
		placements:  map[int]placement{},
	}
}

// errNoProcesses reports a ps call that listed nothing. A machine always has
// processes, so the scan fails instead of answering "no sessions".
var errNoProcesses = errors.New("live: could not list processes")

func (s *Scanner) run(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	return s.cfg.Run(ctx, name, args...)
}

// Scan takes a snapshot.
func (s *Scanner) Scan(ctx context.Context) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.cfg.Now()
	out, err := s.run(ctx, "ps", psArgs...)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Snapshot{}, ctxErr
		}
		return Snapshot{}, fmt.Errorf("%w: %w", errNoProcesses, err)
	}
	tree := parseProcessTree(string(out))
	if len(tree) == 0 {
		return Snapshot{}, errNoProcesses
	}

	projectsDir := filepath.Join(s.cfg.ClaudeDir, "projects")
	reg := readRegistry(filepath.Join(s.cfg.ClaudeDir, "sessions"), projectsDir)
	pids := s.withoutOwn(sessionPIDs(claudePIDs(tree), reg))

	cwds := map[int]string{}
	if len(pids) > 0 {
		out, _ := s.run(ctx, "lsof", lsofArgs(pids)...)
		cwds = parseLsofCwds(string(out))
	}
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	s.place(ctx, now, pids, tree)

	var entries map[int]registryEntry
	if reg != nil {
		entries = reg.entries
	}
	// Transcripts claimed by registry entries are not handed to another
	// session as its newest transcript.
	claimed := map[string]bool{}
	for _, pid := range pids {
		if p := entries[pid].transcriptPath; p != "" {
			claimed[p] = true
		}
	}

	sessions := []Session{}
	seenPaths := map[string]bool{}
	for _, pid := range pids {
		entry, hasEntry := entries[pid]
		cwd := cwds[pid]
		if cwd == "" {
			// lsof timed out or the process just changed: fall back to the
			// cwd Claude Code recorded rather than dropping the session.
			cwd = entry.cwd
		}
		if cwd == "" {
			continue
		}
		session := s.buildSession(pid, cwd, tree[pid], entry, hasEntry, projectsDir, claimed, now)
		if session.TranscriptPath != "" {
			seenPaths[session.TranscriptPath] = true
		}
		sessions = append(sessions, session)
	}
	s.prune(sessions, seenPaths)
	return Snapshot{Sessions: sessions, ScannedAt: now.UTC()}, nil
}

// withoutOwn drops the server's own claude processes from pids.
func (s *Scanner) withoutOwn(pids []int) []int {
	if s.cfg.Own == nil {
		return pids
	}
	own := s.cfg.Own.Running()
	if len(own) == 0 {
		return pids
	}
	return slices.DeleteFunc(pids, func(pid int) bool { return slices.Contains(own, pid) })
}

// place refreshes where the sessions show on a slower cadence, since it
// costs two tmux calls, and right away when a session is new.
func (s *Scanner) place(ctx context.Context, now time.Time, pids []int, tree map[int]process) {
	fresh := now.Sub(s.placedAt) < placementInterval
	for _, pid := range pids {
		if !s.placedPIDs[pid] {
			fresh = false
			break
		}
	}
	if fresh {
		return
	}
	var panes map[string]tmuxPane
	var clients []tmuxClient
	if len(pids) > 0 {
		// tmux fails when no server runs: no panes, no clients.
		out, _ := s.run(ctx, s.cfg.TmuxBin, tmuxPanesArgs...)
		panes = parseTmuxPanes(string(out))
		if len(panes) > 0 {
			out, _ = s.run(ctx, s.cfg.TmuxBin, tmuxClientsArgs...)
			clients = parseTmuxClients(string(out))
		}
	}
	s.placedAt = now
	s.placedPIDs = map[int]bool{}
	s.placements = map[int]placement{}
	for _, pid := range pids {
		s.placedPIDs[pid] = true
		s.placements[pid] = placeSession(pid, tree, panes, clients)
	}
}

func (s *Scanner) buildSession(
	pid int, cwd string, proc process, entry registryEntry, hasEntry bool,
	projectsDir string, claimed map[string]bool, now time.Time,
) Session {
	path := entry.transcriptPath
	if path == "" {
		path = latestTranscript(projectDir(projectsDir, cwd), claimed)
	}
	session := Session{
		ID:       fmt.Sprintf("pid-%d", pid),
		PID:      pid,
		Cwd:      cwd,
		Project:  projectName(cwd),
		Preview:  Preview{LastTools: []ToolUse{}},
		Terminal: s.placements[pid].terminal,
	}
	if hasEntry && entry.sessionID != "" {
		session.ID = entry.sessionID
	}

	var facts transcriptFacts
	var mtime time.Time
	if path != "" {
		var ok bool
		facts, mtime, ok = s.transcript(path)
		if ok {
			session.TranscriptPath = path
			if !hasEntry && facts.sessionID != "" {
				session.ID = facts.sessionID
			}
			session.Branch = facts.branch
			session.StartedAt = facts.startedAt
			session.Preview = facts.preview
			session.PendingToolUse = facts.pending
			session.LastActivity = mtime.UTC().Format(time.RFC3339Nano)
		}
	}

	titles := s.titles[session.ID]
	if facts.aiTitle != "" {
		titles.ai = facts.aiTitle
	}
	if facts.customTitle != "" {
		titles.custom = facts.customTitle
	}
	s.titles[session.ID] = titles
	switch {
	case titles.custom != "":
		session.Title = titles.custom
	case titles.ai != "":
		session.Title = titles.ai
	default:
		session.Title = facts.promptTitle
	}

	if entry.status != "" {
		session.Status = entry.status
		session.StatusFromRegistry = true
	} else {
		session.Status = classifyStatus(classifyInput{
			alive:          true,
			mtime:          mtime,
			cpuPercent:     proc.cpu,
			hasError:       facts.hasError,
			askingForInput: facts.asking,
			pendingToolUse: facts.pending,
		}, now)
	}
	session.Stale = isStale(mtime, s.cfg.StaleAfter, now)
	recent := !mtime.IsZero() && now.Sub(mtime) < recentActivity
	session.Orphaned = s.placements[pid].orphaned && !recent
	s.markBuiltin(&session.Terminal, &session.Orphaned)
	return session
}

// markBuiltin names the built-in terminal whose pty is the session's tab.
// It runs on every scan, unlike placement: the check costs no command, and
// the process tree would name whatever terminal started the server.
func (s *Scanner) markBuiltin(t *Terminal, orphaned *bool) {
	if s.cfg.Builtin == nil {
		return
	}
	id, ok := s.cfg.Builtin.TerminalByTTY(t.TTY)
	if !ok {
		return
	}
	t.App, t.AppName, t.ID, t.HostApp = TerminalAppBuiltin, "Built-in terminal", id, ""
	*orphaned = false
}

// transcript returns the facts of one transcript, reading it only when its
// size or modification time changed since the last scan.
func (s *Scanner) transcript(path string) (transcriptFacts, time.Time, bool) {
	f, err := os.Open(path)
	if err != nil {
		return transcriptFacts{}, time.Time{}, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return transcriptFacts{}, time.Time{}, false
	}
	if cached, ok := s.transcripts[path]; ok && cached.size == info.Size() && cached.mtime.Equal(info.ModTime()) {
		return cached.facts, info.ModTime(), true
	}
	head, errHead := readHead(f, info.Size())
	tail, errTail := readTail(f, info.Size())
	if errHead != nil || errTail != nil {
		return transcriptFacts{}, info.ModTime(), true
	}
	facts := deriveFacts(head, tail)
	s.transcripts[path] = cachedTranscript{size: info.Size(), mtime: info.ModTime(), facts: facts}
	return facts, info.ModTime(), true
}

// prune forgets transcripts and titles of sessions that are gone.
func (s *Scanner) prune(sessions []Session, seenPaths map[string]bool) {
	for path := range s.transcripts {
		if !seenPaths[path] {
			delete(s.transcripts, path)
		}
	}
	live := map[string]bool{}
	for _, session := range sessions {
		live[session.ID] = true
	}
	for id := range s.titles {
		if !live[id] {
			delete(s.titles, id)
		}
	}
}

// latestTranscript returns the most recently modified transcript in dir
// that no registry entry claims, or "".
func latestTranscript(dir string, claimed map[string]bool) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var latest string
	var latestMtime time.Time
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		if claimed[path] {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if latest == "" || info.ModTime().After(latestMtime) {
			latest, latestMtime = path, info.ModTime()
		}
	}
	return latest
}
