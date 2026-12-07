//go:build !windows

package server

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/live"
	"go.kenn.io/agentsview/internal/live/gitsafe"
	"go.kenn.io/agentsview/internal/live/lifecycle"
	"go.kenn.io/agentsview/internal/live/livecfg"
	"go.kenn.io/agentsview/internal/live/pty"
	"go.kenn.io/agentsview/internal/live/terminal"
)

// lifecycleWorld fakes everything the lifecycle routes reach outside the
// server: ps, git, tmux and the user's shell answer from here, and claude
// processes are entries in a map that signals remove. Nothing is run.
type lifecycleWorld struct {
	mu       sync.Mutex
	lines    []string
	running  map[int]bool
	signals  []string
	toplevel map[string]string
	tmux     bool   // a tmux server with session "app" runs
	tmuxPath string // the folder session "app" runs in
}

func newLifecycleWorld(running ...int) *lifecycleWorld {
	w := &lifecycleWorld{running: map[int]bool{}, toplevel: map[string]string{}}
	for _, pid := range running {
		w.running[pid] = true
	}
	return w
}

// run answers commands. Claude 101 runs on ttys005 under shell 50, which
// tmux shows as pane %5 of session main.
func (w *lifecycleWorld) run(_ context.Context, name string, args ...string) ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	base := filepath.Base(name)
	w.lines = append(w.lines, strings.Join(append([]string{base}, args...), " "))
	if base == "git" && len(args) > len(gitsafe.Args) && slices.Equal(args[:len(gitsafe.Args)], gitsafe.Args) {
		// The lifecycle's own options, before every git command.
		args = args[len(gitsafe.Args):]
	}
	switch {
	case base == "ps" && len(args) == 4 && args[0] == "-o" && args[1] == "tty=":
		if w.running[101] {
			return []byte("ttys005\n"), nil
		}
		return nil, errors.New("exit status 1")
	case base == "ps" && args[0] == "-t":
		if w.running[101] {
			return []byte("   50     1\n  101    50\n"), nil
		}
		return []byte("   50     1\n"), nil
	case base == "git" && len(args) == 4 && args[2] == "rev-parse":
		if top, ok := w.toplevel[args[1]]; ok {
			return []byte(top + "\n"), nil
		}
		return nil, errors.New("exit status 128")
	case base == "tmux" && args[0] == "display-message":
		if w.tmux {
			return []byte(w.tmuxPath + "\n"), nil
		}
		return nil, errors.New("exit status 1")
	case base == "tmux" && args[0] == "list-panes":
		return []byte("/dev/ttys005\t%5\tmain\t1\n"), nil
	}
	return nil, nil
}

func (w *lifecycleWorld) Identify(_ context.Context, pid int) (lifecycle.Process, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.running[pid] {
		return lifecycle.Process{}, nil
	}
	return lifecycle.Process{Claude: true, Start: "Thu Dec  4 10:00:00 2026"}, nil
}

func (w *lifecycleWorld) Signal(pid int, sig lifecycle.Signal) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	name := map[lifecycle.Signal]string{lifecycle.SignalTerm: "TERM", lifecycle.SignalKill: "KILL"}[sig]
	w.signals = append(w.signals, name+" "+strconv.Itoa(pid))
	delete(w.running, pid)
	return nil
}

// commands returns the commands run whose first word is one of names.
func (w *lifecycleWorld) commands(names ...string) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for _, line := range w.lines {
		first, _, _ := strings.Cut(line, " ")
		for _, name := range names {
			if first == name {
				out = append(out, line)
			}
		}
	}
	return out
}

func (w *lifecycleWorld) sent() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.signals...)
}

// fakePrint answers claude -p with a summary.
type fakePrint struct{ calls int }

func (p *fakePrint) RunPrint(context.Context, []string, string) ([]byte, error) {
	p.calls++
	return []byte(`{"is_error":false,"result":"","structured_output":{"phase":"in_progress","summary":"Adding the dark mode toggle."}}`), nil
}

// useLifecycle replaces the server's lifecycle service and terminal
// controller with ones that run nothing outside the test. print, when
// set, answers the server's summaries from then on.
func useLifecycle(t *testing.T, srv *Server, w *lifecycleWorld, settings livecfg.Settings, print lifecycle.PrintRunner) {
	t.Helper()
	srv.liveTerminal = terminal.New(terminal.Config{Sessions: srv.live, Run: w.run})
	if print != nil {
		srv.liveLifecycle.summarizer = lifecycle.NewSummarizer(print)
	}
	cfg := lifecycle.Config{
		WorktreeBase: settings.WorktreeDir,
		Home:         t.TempDir(),
		Sessions:     serverLiveSessions{srv},
		Run:          w.run,
		GitBin:       "git",
		TmuxBin:      "tmux",
		Launcher:     liveLauncher{srv},
		Closer:       liveLauncher{srv},
		Processes:    w,
		Signal:       w,
		Summarizer:   srv.liveLifecycle.summarizer,
		Meta:         srv.liveLifecycle.meta,
		Worktrees:    srv.liveLifecycle.worktrees,
	}
	svc, err := lifecycle.New(cfg)
	require.NoError(t, err)
	srv.liveLifecycle.set(svc, settings)
}

// testRepo makes root/app look like a repository: a .git folder, and git
// naming it as its top folder.
func testRepo(t *testing.T, w *lifecycleWorld) (root, repo string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	repo = filepath.Join(root, "app")
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".git"), 0o700))
	w.toplevel[repo] = repo
	return root, repo
}

func decodeBody[T any](t *testing.T, data []byte) T {
	t.Helper()
	var v T
	require.NoError(t, json.Unmarshal(data, &v))
	return v
}

func TestLiveCreateSessionInBuiltinTerminal(t *testing.T) {
	f := newBuiltinFixture(t)
	w := newLifecycleWorld()
	_, repo := testRepo(t, w)
	useLifecycle(t, f.srv, w, livecfg.Settings{DefaultTerminal: "builtin"}, nil)

	status, data := f.do(t, http.MethodPost, "/api/v1/live/sessions", map[string]any{"folder": repo})
	require.Equal(t, http.StatusCreated, status, string(data))

	created := decodeBody[lifecycle.Created](t, data)
	require.NotEmpty(t, created.TerminalID)
	assert.Equal(t, lifecycle.Created{Path: repo, TerminalID: created.TerminalID}, created)
	info, ok := f.srv.builtin.host.Get(created.TerminalID)
	require.True(t, ok)
	assert.Equal(t, repo, info.Cwd)
	assert.Equal(t, "app", info.Title)
	waitTerminalOutput(t, f.srv.builtin.host, created.TerminalID, "ran: claude")
}

func TestLiveCreateSessionInDetachedTmux(t *testing.T) {
	t.Setenv("SHELL", "/bin/zsh")
	for _, name := range pty.InheritedNames(os.Environ()) {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
	t.Setenv("AGENTSVIEW_AUTH_TOKEN", "secret")
	f := newLiveFixture(t, &liveTestSource{})
	w := newLifecycleWorld()
	_, repo := testRepo(t, w)
	useLifecycle(t, f.srv, w, livecfg.Settings{DefaultTerminal: "tmux"}, nil)

	rec := serveJSON(t, f.handler, http.MethodPost, "/api/v1/live/sessions", map[string]any{"folder": repo})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	assert.Equal(t, lifecycle.Created{Path: repo, TmuxSession: "app"}, decodeBody[lifecycle.Created](t, rec.Body.Bytes()))
	assert.Equal(t, []string{
		"tmux display-message -p -t =app: #{session_path}",
		"zsh -l -i -c unset AGENTSVIEW_AUTH_TOKEN; cd " + repo +
			" && tmux new-session -d -s app -c " + repo + " claude",
	}, w.commands("tmux", "zsh"))
}

func TestLiveCreateSessionInRunningTmuxSession(t *testing.T) {
	f := newLiveFixture(t, &liveTestSource{})
	w := newLifecycleWorld()
	w.tmux = true
	_, repo := testRepo(t, w)
	w.tmuxPath = repo
	useLifecycle(t, f.srv, w, livecfg.Settings{DefaultTerminal: "iterm"}, nil)

	rec := serveJSON(t, f.handler, http.MethodPost, "/api/v1/live/sessions", map[string]any{"folder": repo, "tmux": true})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	assert.Equal(t, lifecycle.Created{Path: repo, TmuxSession: "app", TmuxWindow: true}, decodeBody[lifecycle.Created](t, rec.Body.Bytes()))
	assert.Equal(t, []string{
		"tmux display-message -p -t =app: #{session_path}",
		"tmux new-window -t =app: -c " + repo + " claude",
	}, w.commands("tmux"))
	assert.Empty(t, w.commands("osascript"), "a new window of a running tmux session opens no tab")
}

func TestLiveCreateSessionRefuses(t *testing.T) {
	w := newLifecycleWorld()
	root, repo := testRepo(t, w)
	tests := []struct {
		name string
		body map[string]any
		want int
	}{
		{name: "missing folder", body: map[string]any{"folder": filepath.Join(root, "missing")}, want: http.StatusBadRequest},
		{name: "relative folder", body: map[string]any{"folder": "app"}, want: http.StatusBadRequest},
		{name: "branch outside a repository", body: map[string]any{"folder": root, "branch": "b"}, want: http.StatusBadRequest},
		{name: "invalid branch", body: map[string]any{"folder": repo, "branch": "x;rm -rf ~"}, want: http.StatusBadRequest},
		{name: "base without branch", body: map[string]any{"folder": repo, "base_branch": "main"}, want: http.StatusBadRequest},
		{name: "unknown terminal", body: map[string]any{"folder": repo, "terminal": "xterm"}, want: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newLiveFixture(t, &liveTestSource{})
			useLifecycle(t, f.srv, w, livecfg.Settings{DefaultTerminal: "builtin"}, nil)
			rec := serveJSON(t, f.handler, http.MethodPost, "/api/v1/live/sessions", tt.body)
			require.Equal(t, tt.want, rec.Code, rec.Body.String())
			assert.Empty(t, f.srv.builtin.host.List(), "no terminal opened")
		})
	}
}

// liveTmuxSessionAt is a running session in tmux pane %5 on ttys005.
func liveTmuxSessionAt(cwd string) live.Session {
	s := liveTmuxSession()
	s.Cwd = cwd
	return s
}

func TestLiveCloseSessionInTmuxKillsItsPane(t *testing.T) {
	src := &liveTestSource{}
	src.set(liveTmuxSessionAt("/work/alpha"))
	f := newLiveFixture(t, src)
	w := newLifecycleWorld(101)
	useLifecycle(t, f.srv, w, livecfg.Defaults(), nil)

	rec := serveJSON(t, f.handler, http.MethodPost, "/api/v1/live/sessions/aaaaaaaa-0000-4000-8000-000000000001/close", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	assert.JSONEq(t, `{"terminal":"closed"}`, rec.Body.String())
	assert.Equal(t, []string{"TERM 101"}, w.sent())
	assert.Equal(t, []string{
		"tmux list-panes -a -F #{pane_tty}\t#{pane_id}\t#{session_name}\t#{window_index}",
		"tmux list-clients -F #{client_tty}\t#{client_pid}\t#{client_session}",
		"tmux kill-pane -t %5",
	}, w.commands("tmux"))
}

func TestLiveCloseSessionInBuiltinTerminal(t *testing.T) {
	f := newBuiltinFixture(t)
	dir := t.TempDir()
	opened := f.open(t, map[string]string{"command": "claude", "cwd": dir})
	session := liveTestSession(live.StatusIdle)
	session.Cwd = dir
	session.Terminal = live.Terminal{App: live.TerminalAppBuiltin, AppName: "Built-in terminal", ID: opened.ID, TTY: "/dev/ttys005"}
	f.src.set(session)
	w := newLifecycleWorld(101)
	useLifecycle(t, f.srv, w, livecfg.Defaults(), nil)

	status, data := f.do(t, http.MethodPost, "/api/v1/live/sessions/"+session.ID+"/close", nil)
	require.Equal(t, http.StatusOK, status, string(data))

	assert.JSONEq(t, `{"terminal":"closed"}`, string(data))
	_, ok := f.srv.builtin.host.Get(opened.ID)
	assert.False(t, ok, "the built-in terminal is closed")
	assert.Empty(t, w.commands("tmux", "osascript"))
}

func TestLiveKillSessionLeavesItsTab(t *testing.T) {
	src := &liveTestSource{}
	src.set(liveTmuxSessionAt("/work/alpha"))
	f := newLiveFixture(t, src)
	w := newLifecycleWorld(101)
	useLifecycle(t, f.srv, w, livecfg.Defaults(), nil)

	rec := serveJSON(t, f.handler, http.MethodPost, "/api/v1/live/sessions/aaaaaaaa-0000-4000-8000-000000000001/kill", nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())

	assert.Equal(t, []string{"TERM 101"}, w.sent())
	assert.Empty(t, w.commands("tmux"))
}

// gitWorktreeOfApp makes a repository with a worktree on branch x, and
// records it in dataDir as one the app made. git runs with no user or
// system configuration.
func gitWorktreeOfApp(t *testing.T, dataDir string) (root, worktree string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	global := filepath.Join(t.TempDir(), "gitconfig")
	require.NoError(t, os.WriteFile(global, nil, 0o600))
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, name := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(name, "Test")
	}
	for _, name := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(name, "test@example.com")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	repo := filepath.Join(root, "app")
	worktree = filepath.Join(root, "app-x")
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", repo},
		{"-C", repo, "commit", "-q", "--allow-empty", "-m", "init"},
		{"-C", repo, "worktree", "add", "-q", "-b", "x", worktree},
	} {
		out, err := exec.CommandContext(t.Context(), "git", args...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	records := `{"` + worktree + `":{"branch":"x","branch_created":true}}`
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "live-worktrees.json"), []byte(records), 0o600))
	return root, worktree
}

func TestLiveCleanupSession(t *testing.T) {
	dataDir := t.TempDir()
	root, wt := gitWorktreeOfApp(t, dataDir)
	require.NoError(t, os.WriteFile(filepath.Join(wt, "notes.txt"), []byte("draft"), 0o600))
	session := liveTestSession(live.StatusIdle)
	session.Cwd = wt
	src := &liveTestSource{}
	src.set(session)
	f := newLiveFixture(t, src)
	w := newLifecycleWorld(101)
	useLifecycle(t, f.srv, w, livecfg.Settings{DefaultTerminal: "builtin"}, nil)
	svc, err := lifecycle.New(lifecycle.Config{
		Home:     t.TempDir(),
		Sessions: serverLiveSessions{f.srv},
		// git is real; ps, tmux and osascript answer from the world.
		Run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if name == "git" {
				return exec.CommandContext(ctx, name, args...).Output()
			}
			return w.run(ctx, name, args...)
		},
		Closer:    liveLauncher{f.srv},
		Processes: w,
		Signal:    w,
		Worktrees: lifecycle.NewWorktreeRecords(dataDir),
	})
	require.NoError(t, err)
	f.srv.liveLifecycle.set(svc, livecfg.Settings{DefaultTerminal: "builtin"})
	path := "/api/v1/live/sessions/" + session.ID + "/cleanup"

	rec := serveJSON(t, f.handler, http.MethodPost, path, map[string]any{"expected_path": filepath.Join(root, "app-y")})
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"code":"path_changed","error":"the session's worktree is not the one confirmed","path":"`+wt+`"}`, rec.Body.String())

	rec = serveJSON(t, f.handler, http.MethodPost, path, map[string]any{"expected_path": wt})
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"code":"would_lose_work","error":"cleaning up would lose uncommitted changes or unpushed commits","uncommitted":1,"unpushed_commits":0}`, rec.Body.String())
	assert.Empty(t, w.sent(), "the session runs on")
	_, err = os.Stat(wt)
	require.NoError(t, err)

	rec = serveJSON(t, f.handler, http.MethodPost, path, map[string]any{"expected_path": wt, "force": true})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"terminal":"left_open","branch":"x","branch_deleted":true}`, rec.Body.String())
	assert.Equal(t, []string{"TERM 101"}, w.sent())
	_, err = os.Stat(wt)
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestLiveCleanupOfAnEndedSession(t *testing.T) {
	dataDir := t.TempDir()
	_, wt := gitWorktreeOfApp(t, dataDir)
	f := newLiveFixture(t, &liveTestSource{})
	const id = "aaaaaaaa-0000-4000-8000-0000000000e1"
	ended := "2026-11-04T10:00:00Z"
	require.NoError(t, f.db.UpsertSession(t.Context(), db.Session{
		ID: id, Project: "p", Machine: "local", Agent: "claude", Cwd: filepath.Join(wt, "pkg"), EndedAt: &ended,
	}))
	require.NoError(t, f.db.UpsertSession(t.Context(), db.Session{
		ID: "elsewhere", Project: "p", Machine: "local", Agent: "claude", Cwd: t.TempDir(), EndedAt: &ended,
	}))
	w := newLifecycleWorld()
	useLifecycle(t, f.srv, w, livecfg.Settings{DefaultTerminal: "builtin"}, nil)
	svc, err := lifecycle.New(lifecycle.Config{
		Home:      t.TempDir(),
		Sessions:  serverLiveSessions{f.srv},
		Processes: w,
		Signal:    w,
		Worktrees: lifecycle.NewWorktreeRecords(dataDir),
	})
	require.NoError(t, err)
	f.srv.liveLifecycle.set(svc, livecfg.Settings{DefaultTerminal: "builtin"})
	session := "/api/v1/live/sessions/" + id

	rec := serveJSON(t, f.handler, http.MethodGet, session+"/worktree", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"path":"`+wt+`","branch":"x"}`, rec.Body.String())
	for _, other := range []string{"elsewhere", "unknown"} {
		rec = serveJSON(t, f.handler, http.MethodGet, "/api/v1/live/sessions/"+other+"/worktree", nil)
		assert.Equal(t, http.StatusNotFound, rec.Code, other)
	}

	rec = serveJSON(t, f.handler, http.MethodPost, session+"/cleanup", map[string]any{"expected_path": wt})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"terminal":"none","branch":"x","branch_deleted":true}`, rec.Body.String())
	assert.Empty(t, w.sent(), "no process was signalled")
	_, err = os.Stat(wt)
	require.ErrorIs(t, err, os.ErrNotExist)

	rec = serveJSON(t, f.handler, http.MethodGet, session+"/worktree", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code, "the worktree is gone")
	rec = serveJSON(t, f.handler, http.MethodPost, "/api/v1/live/sessions/unknown/cleanup", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
}

func TestLiveCleanupRefusesWorktreeMadeByHand(t *testing.T) {
	_, wt := gitWorktreeOfApp(t, t.TempDir())
	session := liveTestSession(live.StatusIdle)
	session.Cwd = wt
	src := &liveTestSource{}
	src.set(session)
	f := newLiveFixture(t, src)
	w := newLifecycleWorld(101)
	// The server's own records, in its data dir, do not hold the worktree.
	useLifecycle(t, f.srv, w, livecfg.Settings{DefaultTerminal: "builtin"}, nil)
	svc, err := lifecycle.New(lifecycle.Config{
		Home:      t.TempDir(),
		Sessions:  serverLiveSessions{f.srv},
		Processes: w,
		Signal:    w,
		Worktrees: f.srv.liveLifecycle.worktrees,
	})
	require.NoError(t, err)
	f.srv.liveLifecycle.set(svc, livecfg.Settings{DefaultTerminal: "builtin"})

	rec := serveJSON(t, f.handler, http.MethodPost, "/api/v1/live/sessions/"+session.ID+"/cleanup", nil)

	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"code":"not_app_worktree"`)
	assert.Empty(t, w.sent())
	_, err = os.Stat(wt)
	require.NoError(t, err)
}

func TestLiveSessionActionErrors(t *testing.T) {
	const id = "aaaaaaaa-0000-4000-8000-000000000001"
	tests := []struct {
		name    string
		path    string
		body    any
		running []int
		want    int
	}{
		{name: "close unknown session", path: "/api/v1/live/sessions/nope/close", running: []int{101}, want: http.StatusNotFound},
		{name: "close ended process", path: "/api/v1/live/sessions/" + id + "/close", want: http.StatusConflict},
		{name: "kill ended process", path: "/api/v1/live/sessions/" + id + "/kill", want: http.StatusConflict},
		{name: "cleanup a folder that is no worktree", path: "/api/v1/live/sessions/" + id + "/cleanup", running: []int{101}, want: http.StatusConflict},
		{name: "reattach a session a client shows", path: "/api/v1/live/sessions/" + id + "/reattach", body: map[string]string{}, running: []int{101}, want: http.StatusConflict},
		{name: "reattach to an unknown terminal", path: "/api/v1/live/sessions/" + id + "/reattach", body: map[string]string{"terminal": "tmux"}, running: []int{101}, want: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := &liveTestSource{}
			src.set(liveTmuxSessionAt(t.TempDir()))
			f := newLiveFixture(t, src)
			w := newLifecycleWorld(tt.running...)
			useLifecycle(t, f.srv, w, livecfg.Settings{DefaultTerminal: "builtin"}, nil)

			rec := serveJSON(t, f.handler, http.MethodPost, tt.path, tt.body)
			require.Equal(t, tt.want, rec.Code, rec.Body.String())
			assert.Empty(t, w.sent(), "no process was signalled")
			assert.Empty(t, w.commands("tmux", "osascript"))
		})
	}
}

func TestLiveFoldersListsRecentFoldersThatExist(t *testing.T) {
	f := newLiveFixture(t, &liveTestSource{})
	shop, api := t.TempDir(), t.TempDir()
	// Folders a new session cannot start in, though they exist here.
	hidden := filepath.Join(t.TempDir(), "zero​width")
	require.NoError(t, os.Mkdir(hidden, 0o755))
	elsewhere := t.TempDir()
	// This machine's sessions under its identity, and under a former key
	// recorded as its alias.
	identity, renamed := t.TempDir(), t.TempDir()
	f.srv.cfg.InstallationID = "this-mac"
	local := f.srv.localMachineName()
	require.Equal(t, "this-mac", local)
	require.NoError(t, f.db.SetSyncState(t.Context(), db.MachineAliasKeyPrefix+"old-mac", local))
	require.NoError(t, f.db.SetSyncState(t.Context(), db.MachineAliasKeyPrefix+"other-old", "laptop"))
	for _, s := range []struct{ id, cwd, ended, machine string }{
		{"s7", identity, "2026-10-02T10:00:00Z", local},
		{"s8", renamed, "2026-10-01T10:00:00Z", "old-mac"},
		{"s9", elsewhere, "2026-10-03T10:00:00Z", "other-old"},
		{"s1", shop, "2026-11-01T10:00:00Z", "local"},
		{"s2", filepath.Join(shop, "gone"), "2026-11-03T10:00:00Z", "local"},
		{"s3", api, "2026-11-02T10:00:00Z", "local"},
		{"s4", shop, "2026-11-04T10:00:00Z", "local"},
		{"s5", hidden, "2026-11-05T10:00:00Z", "local"},
		{"s6", elsewhere, "2026-11-06T10:00:00Z", "laptop"},
	} {
		require.NoError(t, f.db.UpsertSession(t.Context(), db.Session{
			ID: s.id, Project: "p", Machine: s.machine, Agent: "claude", Cwd: s.cwd, EndedAt: &s.ended,
		}))
	}

	rec := serveJSON(t, f.handler, http.MethodGet, "/api/v1/live/folders", nil)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"folders":["`+shop+`","`+api+`","`+identity+`","`+renamed+`"]}`, rec.Body.String())
}

func TestLiveSummaries(t *testing.T) {
	session := liveTestSession(live.StatusIdle)
	transcript := filepath.Join(t.TempDir(), "s.jsonl")
	require.NoError(t, os.WriteFile(transcript, []byte(
		`{"type":"user","message":{"role":"user","content":"Add a dark mode toggle"}}`+"\n"), 0o600))
	session.TranscriptPath = transcript
	body := map[string]any{"ids": []string{session.ID, "gone"}}

	t.Run("off", func(t *testing.T) {
		src := &liveTestSource{}
		src.set(session)
		f := newLiveFixture(t, src)
		print := &fakePrint{}
		useLifecycle(t, f.srv, newLifecycleWorld(), livecfg.Defaults(), print)
		rec := serveJSON(t, f.handler, http.MethodPost, "/api/v1/live/summaries", body)
		require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), `"code":"summaries_off"`)
		assert.Zero(t, print.calls)
	})
	t.Run("off, asked for by the user", func(t *testing.T) {
		src := &liveTestSource{}
		src.set(session)
		f := newLiveFixture(t, src)
		print := &fakePrint{}
		useLifecycle(t, f.srv, newLifecycleWorld(), livecfg.Defaults(), print)
		onDemand := map[string]any{"ids": []string{session.ID}, "on_demand": true}
		rec := serveJSON(t, f.handler, http.MethodPost, "/api/v1/live/summaries", onDemand)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

		got := decodeBody[liveSummariesResponse](t, rec.Body.Bytes())
		result := got.Summaries[session.ID]
		require.NotNil(t, result.Summary, result.Error)
		assert.Equal(t, "Adding the dark mode toggle.", result.Summary.Text)
		assert.Equal(t, 1, print.calls)
	})
	t.Run("on", func(t *testing.T) {
		src := &liveTestSource{}
		src.set(session)
		f := newLiveFixture(t, src)
		print := &fakePrint{}
		useLifecycle(t, f.srv, newLifecycleWorld(), livecfg.Settings{DefaultTerminal: "builtin", Summaries: true}, print)
		rec := serveJSON(t, f.handler, http.MethodPost, "/api/v1/live/summaries", body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

		got := decodeBody[liveSummariesResponse](t, rec.Body.Bytes())
		require.Len(t, got.Summaries, 1, "an ID no running session has is left out")
		result := got.Summaries[session.ID]
		require.NotNil(t, result.Summary, result.Error)
		assert.Equal(t, "in_progress", result.Summary.Phase)
		assert.Equal(t, "Adding the dark mode toggle.", result.Summary.Text)
		assert.Equal(t, 1, print.calls)
	})
	t.Run("no IDs", func(t *testing.T) {
		f := newLiveFixture(t, &liveTestSource{})
		useLifecycle(t, f.srv, newLifecycleWorld(), livecfg.Settings{DefaultTerminal: "builtin", Summaries: true}, &fakePrint{})
		rec := serveJSON(t, f.handler, http.MethodPost, "/api/v1/live/summaries", map[string]any{"ids": []string{}})
		assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	})
}

func TestLiveSettingsSaveKeepsSummaries(t *testing.T) {
	session := liveTestSession(live.StatusIdle)
	transcript := filepath.Join(t.TempDir(), "s.jsonl")
	require.NoError(t, os.WriteFile(transcript, []byte(
		`{"type":"user","message":{"role":"user","content":"Add a dark mode toggle"}}`+"\n"), 0o600))
	session.TranscriptPath = transcript
	src := &liveTestSource{}
	src.set(session)
	f := newLiveFixture(t, src)
	// A claude that cannot start: a service that made a summarizer of its
	// own on the save would answer with its error.
	f.srv.livePrint = &lifecycle.ExecPrintRunner{Bin: filepath.Join(t.TempDir(), "missing-claude")}
	print := &fakePrint{}
	settings := livecfg.Settings{DefaultTerminal: "builtin", Summaries: true}
	useLifecycle(t, f.srv, newLifecycleWorld(), settings, print)
	body := map[string]any{"ids": []string{session.ID}}

	rec := serveJSON(t, f.handler, http.MethodPost, "/api/v1/live/summaries", body)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = serveJSON(t, f.handler, http.MethodPut, "/api/v1/live/settings", map[string]any{
		"default_folder": "", "ask_for_folder": true, "worktree_dir": "", "default_terminal": "iterm", "summaries": true, "create_pr_prompt": "", "ask_before_agent_resume": true,
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = serveJSON(t, f.handler, http.MethodPost, "/api/v1/live/summaries", body)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	result := decodeBody[liveSummariesResponse](t, rec.Body.Bytes()).Summaries[session.ID]
	require.NotNil(t, result.Summary, result.Error)
	assert.Equal(t, "Adding the dark mode toggle.", result.Summary.Text)
	assert.Equal(t, 1, print.calls, "the summary made before the save is still kept")
}

func TestLiveMeta(t *testing.T) {
	const id = "aaaaaaaa-0000-4000-8000-000000000001"
	f := newLiveFixture(t, &liveTestSource{})
	useLifecycle(t, f.srv, newLifecycleWorld(), livecfg.Defaults(), nil)

	rec := serveJSON(t, f.handler, http.MethodPut, "/api/v1/live/sessions/"+id+"/meta",
		map[string]string{"title": "  Dark mode  ", "description": "Follow the system setting"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"title":"Dark mode","description":"Follow the system setting"}`, rec.Body.String())

	rec = serveJSON(t, f.handler, http.MethodPut, "/api/v1/live/sessions/"+id+"/meta", map[string]string{"description": ""})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = serveJSON(t, f.handler, http.MethodGet, "/api/v1/live/meta", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"meta":{"`+id+`":{"title":"Dark mode"}}}`, rec.Body.String())

	info, err := os.Stat(filepath.Join(f.dir, "live-meta.json"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	rec = serveJSON(t, f.handler, http.MethodPut, "/api/v1/live/sessions/pid-101/meta", map[string]string{"title": "x"})
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
}

func TestLiveSettings(t *testing.T) {
	f := newLiveFixture(t, &liveTestSource{})
	w := newLifecycleWorld()
	root, _ := testRepo(t, w)
	configPath := filepath.Join(f.dir, "config.toml")
	require.NoError(t, os.WriteFile(configPath, []byte("github_token = \"keep\"\n\n[live]\nnotifications = false\n"), 0o600))
	f.srv.liveLifecycle = f.srv.loadLiveLifecycle()

	rec := serveJSON(t, f.handler, http.MethodGet, "/api/v1/live/settings", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"default_folder":"","ask_for_folder":true,"worktree_dir":"","default_terminal":"builtin","summaries":false,"create_pr_prompt":"","ask_before_agent_resume":true}`, rec.Body.String())

	rec = serveJSON(t, f.handler, http.MethodPut, "/api/v1/live/settings", map[string]any{
		"default_folder": " " + root + " ", "ask_for_folder": false, "worktree_dir": "", "default_terminal": "tmux", "summaries": true,
		"create_pr_prompt": " /create-pr\n", "ask_before_agent_resume": false,
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"default_folder":"`+root+`","ask_for_folder":false,"worktree_dir":"","default_terminal":"tmux","summaries":true,"create_pr_prompt":"/create-pr","ask_before_agent_resume":false}`, rec.Body.String())

	saved, raw, err := livecfg.Read(configPath)
	require.NoError(t, err)
	assert.Equal(t, livecfg.Settings{DefaultFolder: root, DefaultTerminal: "tmux", Summaries: true, CreatePRPrompt: "/create-pr", AskBeforeAgentResume: false}, saved)
	rec = serveJSON(t, f.handler, http.MethodGet, "/api/v1/live/settings", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"create_pr_prompt":"/create-pr"`, "the saved settings are served")
	assert.Equal(t, false, raw["notifications"], "keys the settings do not know stay")
	data, err := os.ReadFile(configPath)
	require.NoError(t, err)
	assert.Contains(t, string(data), `github_token = "keep"`, "other settings stay")

	for name, body := range map[string]map[string]any{
		"relative folder":         {"default_folder": "code", "ask_for_folder": true, "worktree_dir": "", "default_terminal": "builtin", "summaries": false, "create_pr_prompt": "", "ask_before_agent_resume": true},
		"unknown terminal":        {"default_folder": "", "ask_for_folder": true, "worktree_dir": "", "default_terminal": "xterm", "summaries": false, "create_pr_prompt": "", "ask_before_agent_resume": true},
		"escape in the PR prompt": {"default_folder": "", "ask_for_folder": true, "worktree_dir": "", "default_terminal": "builtin", "summaries": false, "create_pr_prompt": "/create-pr\x1b", "ask_before_agent_resume": true},
	} {
		t.Run(name, func(t *testing.T) {
			rec := serveJSON(t, f.handler, http.MethodPut, "/api/v1/live/settings", body)
			assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			again, _, err := livecfg.Read(configPath)
			require.NoError(t, err)
			assert.Equal(t, saved, again, "nothing was written")
		})
	}
}

func TestLiveLifecycleRoutesUnavailableOutsideLocalDaemon(t *testing.T) {
	detached := newLiveFixture(t, &liveTestSource{})
	require.NoError(t, detached.db.ClearHostSources(t.Context()))
	require.NoError(t, detached.db.EnableArchiveOnly(t.Context()))
	w := newLifecycleWorld(101)
	useLifecycle(t, detached.srv, w, livecfg.Defaults(), nil)

	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/live/settings"},
		{http.MethodGet, "/api/v1/live/folders"},
		{http.MethodGet, "/api/v1/live/meta"},
		{http.MethodPost, "/api/v1/live/sessions/aaaaaaaa-0000-4000-8000-000000000001/kill"},
	} {
		t.Run(route.method+" "+route.path, func(t *testing.T) {
			rec := serveJSON(t, detached.handler, route.method, route.path, nil)
			assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
		})
	}
	assert.Empty(t, w.sent())
}

func TestLiveLifecycleRoutesRefuseCallersOffThisMachine(t *testing.T) {
	src := &liveTestSource{}
	src.set(liveTmuxSessionAt("/work/alpha"))
	f := newLiveFixture(t, src)
	w := newLifecycleWorld(101)
	useLifecycle(t, f.srv, w, livecfg.Defaults(), nil)
	session := "/api/v1/live/sessions/aaaaaaaa-0000-4000-8000-000000000001"

	routes := []struct{ method, path string }{
		{http.MethodGet, "/api/v1/live/settings"},
		{http.MethodPut, "/api/v1/live/settings"},
		{http.MethodGet, "/api/v1/live/folders"},
		{http.MethodPost, "/api/v1/live/sessions"},
		{http.MethodPost, session + "/close"},
		{http.MethodPost, session + "/kill"},
		{http.MethodPost, session + "/cleanup"},
		{http.MethodGet, session + "/worktree"},
		{http.MethodPost, session + "/reattach"},
		{http.MethodPost, "/api/v1/live/summaries"},
		{http.MethodPut, session + "/meta"},
	}
	callers := []struct {
		name string
		opt  syncRouteRequestOption
	}{
		{"another machine", withRemoteAddr("192.0.2.7:51000")},
		{"through a proxy", func(r *http.Request) { r.Header.Set("X-Forwarded-For", "192.0.2.7") }},
	}
	for _, route := range routes {
		for _, caller := range callers {
			t.Run(route.method+" "+route.path+" from "+caller.name, func(t *testing.T) {
				rec := serveJSON(t, f.handler, route.method, route.path, map[string]any{}, caller.opt)
				assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
				assert.Contains(t, rec.Body.String(), "only available to this machine")
			})
		}
	}
	assert.Empty(t, w.sent(), "no session was ended")

	// The overrides stay readable, and this machine's app passes the gate.
	rec := serveJSON(t, f.handler, http.MethodGet, "/api/v1/live/meta", nil, withRemoteAddr("192.0.2.7:51000"))
	assert.NotEqual(t, http.StatusForbidden, rec.Code, rec.Body.String())
	rec = serveJSON(t, f.handler, http.MethodPost, session+"/kill", nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"TERM 101"}, w.sent())
}

func TestLiveLifecycleErrorCodes(t *testing.T) {
	for _, tt := range []struct {
		err  error
		code string
	}{
		{lifecycle.ErrBranchCheckedOut, "branch_checked_out"},
		{lifecycle.ErrSubmodules, "worktree_has_submodules"},
		{lifecycle.ErrBranchExists, "branch_exists"},
		{lifecycle.ErrNotAppWorktree, "not_app_worktree"},
		{lifecycle.ErrPathTaken, ""},
	} {
		got := liveLifecycleError("start session", fmt.Errorf("lifecycle: step: %w", tt.err))
		var apiErr *apiResponseError
		require.ErrorAs(t, got, &apiErr)
		assert.Equal(t, http.StatusConflict, apiErr.Status, tt.err.Error())
		assert.Equal(t, tt.code, apiErr.Code)
		assert.Equal(t, tt.err.Error(), apiErr.Message, "no wrapping, no paths")
	}
}
