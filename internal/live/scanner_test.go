//go:build !windows

package live

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	alphaID = "aaaaaaaa-0000-4000-8000-000000000001"
	betaID  = "bbbbbbbb-0000-4000-8000-000000000002"
	gammaID = "cccccccc-0000-4000-8000-000000000003"
)

var scanNow = time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

// fakeCommands answers ps, lsof and tmux from testdata/commands and counts
// the calls.
type fakeCommands struct {
	t     *testing.T
	mu    sync.Mutex
	calls []string
	fail  map[string]bool
}

func (f *fakeCommands) run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := name
	if name == "tmux" {
		key = "tmux-" + strings.TrimPrefix(args[0], "list-")
	}
	f.calls = append(f.calls, key)
	if f.fail[key] {
		return nil, errors.New("exit status 1")
	}
	out, err := os.ReadFile(filepath.Join("testdata", "commands", key+".txt"))
	require.NoError(f.t, err)
	return out, nil
}

func (f *fakeCommands) count(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == key {
			n++
		}
	}
	return n
}

// claudeFixture copies testdata/claude into a temp dir and sets transcript
// modification times relative to scanNow.
func claudeFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.CopyFS(dir, os.DirFS(filepath.Join("testdata", "claude"))))
	for path, age := range map[string]time.Duration{
		"projects/-work-alpha/" + alphaID + ".jsonl": 2 * time.Second,
		"projects/-work-beta/" + betaID + ".jsonl":   5 * time.Minute,
		"projects/-work-gamma/" + gammaID + ".jsonl": 2 * time.Hour,
		"projects/-work-gamma/old.jsonl":             3 * time.Hour,
	} {
		mtime := scanNow.Add(-age)
		require.NoError(t, os.Chtimes(filepath.Join(dir, path), mtime, mtime))
	}
	return dir
}

func newFixtureScanner(t *testing.T, dir string, now *time.Time) (*Scanner, *fakeCommands) {
	t.Helper()
	cmds := &fakeCommands{t: t, fail: map[string]bool{}}
	scanner := NewScanner(ScannerConfig{
		ClaudeDir: dir,
		Run:       cmds.run,
		Now:       func() time.Time { return *now },
	})
	return scanner, cmds
}

func TestScannerSnapshot(t *testing.T) {
	dir := claudeFixture(t)
	now := scanNow
	scanner, _ := newFixtureScanner(t, dir, &now)

	snap, err := scanner.Scan(t.Context())
	require.NoError(t, err)

	projects := filepath.Join(dir, "projects")
	want := []Session{
		{
			ID:                 alphaID,
			PID:                101,
			Cwd:                "/work/alpha",
			Project:            "alpha",
			Branch:             "feature/dark-mode",
			Status:             StatusWorking,
			StatusFromRegistry: true,
			LastActivity:       "2026-01-01T09:59:58Z",
			StartedAt:          "2026-01-01T09:00:00.000Z",
			Title:              "Dark mode toggle",
			Preview: Preview{
				LastUserMessage:   "Add a dark mode toggle\nIt should follow the system setting",
				LastAssistantText: "Let me look at the settings.",
				AssistantIsNewer:  true,
				LastTools: []ToolUse{
					{Name: "Read", Input: "/work/alpha/settings.ts", Warnings: []string{}},
				},
				MessageCount: 2,
			},
			PendingToolUse: true,
			TranscriptPath: filepath.Join(projects, "-work-alpha", alphaID+".jsonl"),
			Terminal:       Terminal{App: "iterm", AppName: "iTerm2", TTY: "/dev/ttys001"},
		},
		{
			// The registry status is unknown, so the heuristics decide: the
			// assistant asked a question.
			ID:           betaID,
			PID:          102,
			Cwd:          "/work/beta",
			Project:      "beta",
			Branch:       "fix/flaky-login",
			Status:       StatusWaiting,
			LastActivity: "2026-01-01T09:55:00Z",
			StartedAt:    "2026-01-01T08:00:00.000Z",
			Title:        "Flaky login test",
			Preview: Preview{
				LastUserMessage:   "Fix the flaky login test",
				LastAssistantText: "The test races the session refresh. Shall I proceed with the fix?",
				AssistantIsNewer:  true,
				LastTools:         []ToolUse{},
				MessageCount:      3,
			},
			TranscriptPath: filepath.Join(projects, "-work-beta", betaID+".jsonl"),
			Terminal: Terminal{
				App: "iterm", AppName: "iTerm2", TTY: "/dev/ttys003",
				Tmux: &TmuxPane{Session: "work", Window: 1, Pane: 0},
			},
		},
		{
			// A half-written registry file still marks the process as a
			// session; its transcript is the newest in its project dir.
			ID:           gammaID,
			PID:          104,
			Cwd:          "/work/gamma",
			Project:      "gamma",
			Status:       StatusIdle,
			LastActivity: "2026-01-01T08:00:00Z",
			StartedAt:    "2026-01-01T07:00:00.000Z",
			Title:        "Summarize the build logs",
			Preview: Preview{
				LastUserMessage:   "Summarize the build logs",
				LastAssistantText: "Done: the build passed.",
				AssistantIsNewer:  true,
				LastTools:         []ToolUse{},
				MessageCount:      2,
			},
			TranscriptPath: filepath.Join(projects, "-work-gamma", gammaID+".jsonl"),
			Stale:          true,
			Orphaned:       true,
			Terminal:       Terminal{App: "unknown", AppName: "Unknown", TTY: "/dev/ttys004"},
		},
	}
	assert.Equal(t, want, snap.Sessions)
	assert.Equal(t, scanNow, snap.ScannedAt)
}

func TestScannerReadsUnchangedTranscriptOnce(t *testing.T) {
	dir := claudeFixture(t)
	now := scanNow
	scanner, _ := newFixtureScanner(t, dir, &now)
	path := filepath.Join(dir, "projects", "-work-gamma", gammaID+".jsonl")

	_, err := scanner.Scan(t.Context())
	require.NoError(t, err)

	// Same size and modification time, different content: the cached facts
	// stay.
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	info, err := os.Stat(path)
	require.NoError(t, err)
	same := strings.Replace(string(data), "Summarize the build logs", "Summarize the test logs!", 1)
	require.Len(t, same, len(data))
	require.NoError(t, os.WriteFile(path, []byte(same), 0o600))
	require.NoError(t, os.Chtimes(path, info.ModTime(), info.ModTime()))

	snap, err := scanner.Scan(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "Summarize the build logs", sessionByPID(t, snap, 104).Title)

	// A new modification time: read again.
	mtime := info.ModTime().Add(time.Second)
	require.NoError(t, os.Chtimes(path, mtime, mtime))
	snap, err = scanner.Scan(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "Summarize the test logs!", sessionByPID(t, snap, 104).Title)
}

func TestScannerKeepsTitleAfterItLeavesTheTail(t *testing.T) {
	dir := claudeFixture(t)
	now := scanNow
	scanner, _ := newFixtureScanner(t, dir, &now)
	path := filepath.Join(dir, "projects", "-work-alpha", alphaID+".jsonl")

	_, err := scanner.Scan(t.Context())
	require.NoError(t, err)

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	for range tailLines + 5 {
		_, err = f.WriteString(`{"type":"progress","sessionId":"` + alphaID + `"}` + "\n")
		require.NoError(t, err)
	}
	require.NoError(t, f.Close())

	snap, err := scanner.Scan(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "Dark mode toggle", sessionByPID(t, snap, 101).Title)
}

func TestScannerPlacesSessionsOnASlowerCadence(t *testing.T) {
	dir := claudeFixture(t)
	now := scanNow
	scanner, cmds := newFixtureScanner(t, dir, &now)

	_, err := scanner.Scan(t.Context())
	require.NoError(t, err)
	now = now.Add(10 * time.Second)
	_, err = scanner.Scan(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 1, cmds.count("tmux-panes"))
	assert.Equal(t, 2, cmds.count("ps"))
	assert.Equal(t, 2, cmds.count("lsof"))

	now = now.Add(placementInterval)
	_, err = scanner.Scan(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 2, cmds.count("tmux-panes"))
}

func TestScannerFallsBackToRegistryCwd(t *testing.T) {
	dir := claudeFixture(t)
	now := scanNow
	scanner, cmds := newFixtureScanner(t, dir, &now)
	cmds.fail["lsof"] = true

	snap, err := scanner.Scan(t.Context())
	require.NoError(t, err)
	// 101 and 102 have registry cwds; 104's registry file is unreadable.
	require.Len(t, snap.Sessions, 2)
	assert.Equal(t, "/work/alpha", snap.Sessions[0].Cwd)
	assert.Equal(t, "/work/beta", snap.Sessions[1].Cwd)
}

func TestScannerWithoutRegistryKeepsEveryClaudeProcess(t *testing.T) {
	dir := claudeFixture(t)
	require.NoError(t, os.RemoveAll(filepath.Join(dir, "sessions")))
	now := scanNow
	scanner, _ := newFixtureScanner(t, dir, &now)

	snap, err := scanner.Scan(t.Context())
	require.NoError(t, err)
	pids := []int{}
	for _, s := range snap.Sessions {
		pids = append(pids, s.PID)
	}
	// 103 has no cwd in the lsof output, so it is dropped.
	assert.Equal(t, []int{101, 102, 104}, pids)
	assert.False(t, snap.Sessions[0].StatusFromRegistry)
	assert.Equal(t, alphaID, snap.Sessions[0].ID)
}

func TestScannerFailsWhenPsFails(t *testing.T) {
	now := scanNow
	scanner, cmds := newFixtureScanner(t, claudeFixture(t), &now)
	cmds.fail["ps"] = true

	_, err := scanner.Scan(t.Context())
	require.ErrorIs(t, err, errNoProcesses)
}

func sessionByPID(t *testing.T, snap Snapshot, pid int) Session {
	t.Helper()
	for _, s := range snap.Sessions {
		if s.PID == pid {
			return s
		}
	}
	require.FailNowf(t, "session missing", "pid %d", pid)
	return Session{}
}

// fakeBuiltin maps ttys to built-in terminal IDs.
type fakeBuiltin map[string]string

func (f fakeBuiltin) TerminalByTTY(tty string) (string, bool) {
	id, ok := f[tty]
	return id, ok
}

func TestScannerNamesBuiltinTerminals(t *testing.T) {
	dir := claudeFixture(t)
	now := scanNow
	cmds := &fakeCommands{t: t, fail: map[string]bool{}}
	scanner := NewScanner(ScannerConfig{
		ClaudeDir: dir,
		Run:       cmds.run,
		Now:       func() time.Time { return now },
		// gamma's own tty, and the tmux client tty beta's pane shows in.
		Builtin: fakeBuiltin{"/dev/ttys004": "t-gamma", "/dev/ttys003": "t-beta"},
	})

	snap, err := scanner.Scan(t.Context())
	require.NoError(t, err)
	byID := map[string]Session{}
	for _, s := range snap.Sessions {
		byID[s.ID] = s
	}
	builtin := func(id, tty string) Terminal {
		return Terminal{App: TerminalAppBuiltin, AppName: "Built-in terminal", ID: id, TTY: tty}
	}

	assert.Equal(t, Terminal{App: "iterm", AppName: "iTerm2", TTY: "/dev/ttys001"}, byID[alphaID].Terminal)
	beta := builtin("t-beta", "/dev/ttys003")
	beta.Tmux = &TmuxPane{Session: "work", Window: 1, Pane: 0}
	assert.Equal(t, beta, byID[betaID].Terminal)
	assert.Equal(t, builtin("t-gamma", "/dev/ttys004"), byID[gammaID].Terminal)
	assert.False(t, byID[gammaID].Orphaned, "the app shows it")
}

// ownProcesses lists the server's own claude processes.
type ownProcesses []int

func (o ownProcesses) Running() []int { return o }

func TestScannerLeavesOutOwnProcesses(t *testing.T) {
	dir := claudeFixture(t)
	now := scanNow
	cmds := &fakeCommands{t: t, fail: map[string]bool{}}
	scanner := NewScanner(ScannerConfig{
		ClaudeDir: dir,
		Run:       cmds.run,
		Now:       func() time.Time { return now },
		// 102 is a summary's `claude -p` run; 999 has already exited.
		Own: ownProcesses{102, 999},
	})

	snap, err := scanner.Scan(t.Context())
	require.NoError(t, err)
	pids := []int{}
	for _, s := range snap.Sessions {
		pids = append(pids, s.PID)
	}
	assert.Equal(t, []int{101, 104}, pids)
}
