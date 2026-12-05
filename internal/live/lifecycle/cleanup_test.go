package lifecycle

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/live"
	"go.kenn.io/agentsview/internal/live/work"
)

// cleanupFixture is a root holding repository "app" and the session
// being cleaned up.
type cleanupFixture struct {
	root, repo string
	signaller  *recordingSignaller
	svc        *Service
}

// noTTY answers ps as for a session without a tab.
func noTTY() *recorder {
	return &recorder{handle: func(name string, args []string) ([]byte, error) {
		if name == "ps" && args[0] == "-o" {
			return []byte("??\n"), nil
		}
		return nil, nil
	}}
}

func newCleanupFixture(t *testing.T, repoName string, sessions ...live.Session) *cleanupFixture {
	t.Helper()
	isolateGit(t)
	f := &cleanupFixture{root: tempRoot(t), signaller: &recordingSignaller{}}
	f.repo = initRepo(t, filepath.Join(f.root, repoName))
	f.svc = newTestService(t, Config{
		Sessions: &fakeSessions{sessions: sessions},
		Signal:   f.signaller,
	}, noTTY())
	return f
}

// sessionIn returns a session with ID s1 working in cwd.
func sessionIn(cwd string, status live.Status) live.Session {
	return live.Session{ID: "s1", PID: 1000, Cwd: cwd, Status: status}
}

// addWorktree adds a worktree of a new branch at path, as made by hand.
func (f *cleanupFixture) addWorktree(t *testing.T, branch, path string) string {
	t.Helper()
	gitIn(t, f.repo, "worktree", "add", "-q", "-b", branch, path)
	return path
}

// appWorktree adds a worktree of a new branch at path and records it as
// Create does when it makes both.
func (f *cleanupFixture) appWorktree(t *testing.T, branch, path string) string {
	t.Helper()
	f.addWorktree(t, branch, path)
	require.NoError(t, f.svc.records.put(path, &worktreeRecord{Branch: branch, BranchCreated: true}))
	return path
}

// setSessions replaces the live snapshot, fresh scans included.
func (f *cleanupFixture) setSessions(sessions ...live.Session) {
	f.svc.sessions = &fakeSessions{sessions: sessions}
	f.svc.fresh = f.svc.sessions
}

func worktreeList(t *testing.T, repo string) string {
	t.Helper()
	return gitIn(t, repo, "worktree", "list", "--porcelain")
}

func TestCleanupRemovesWorktreeAndBranch(t *testing.T) {
	f := newCleanupFixture(t, "app")
	wt := f.appWorktree(t, "feature/x", filepath.Join(f.root, "app-feature-x"))
	f.setSessions(sessionIn(wt, live.StatusIdle))

	result, err := f.svc.Cleanup(t.Context(), "s1", CleanupRequest{ExpectedPath: wt})
	require.NoError(t, err)

	assert.Equal(t, CleanupResult{Terminal: TerminalNone, Branch: "feature/x", BranchDeleted: true}, result)
	assert.Equal(t, []Signal{SignalTerm}, f.signaller.sent)
	assert.False(t, exists(wt))
	assert.False(t, branchExists(t, f.repo, "feature/x"))
	assert.Equal(t, "worktree "+f.repo, firstLine(worktreeList(t, f.repo)))
	assert.True(t, exists(f.repo))
	_, recorded, err := f.svc.records.get(wt)
	require.NoError(t, err)
	assert.False(t, recorded, "the record goes with the worktree")
}

func TestCleanupFromSubfolderOfWorktree(t *testing.T) {
	f := newCleanupFixture(t, "app")
	wt := f.appWorktree(t, "x", filepath.Join(f.root, "app-x"))
	sub := filepath.Join(wt, "pkg")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	f.setSessions(sessionIn(sub, live.StatusFinished))

	result, err := f.svc.Cleanup(t.Context(), "s1", CleanupRequest{})
	require.NoError(t, err)

	assert.True(t, result.BranchDeleted)
	assert.False(t, exists(wt))
	assert.Empty(t, f.signaller.sent, "a finished session is not signalled")
}

func TestCleanupKeepsBranchItDidNotCreate(t *testing.T) {
	f := newCleanupFixture(t, "app")
	gitIn(t, f.repo, "branch", "shared")
	wt := filepath.Join(f.root, "app-shared")
	gitIn(t, f.repo, "worktree", "add", "-q", wt, "shared")
	gitIn(t, wt, "commit", "-q", "--allow-empty", "-m", "kept on the branch")
	require.NoError(t, f.svc.records.put(wt, &worktreeRecord{Branch: "shared"}))
	f.setSessions(sessionIn(wt, live.StatusFinished))

	result, err := f.svc.Cleanup(t.Context(), "s1", CleanupRequest{})
	require.NoError(t, err, "the commit stays on the branch: nothing is lost")

	assert.Equal(t, CleanupResult{Terminal: TerminalNone, Branch: "shared"}, result)
	assert.False(t, exists(wt))
	assert.True(t, branchExists(t, f.repo, "shared"))
}

func TestCleanupKeepsBranchSwitchedTo(t *testing.T) {
	f := newCleanupFixture(t, "app")
	wt := f.appWorktree(t, "made", filepath.Join(f.root, "app-made"))
	gitIn(t, wt, "checkout", "-q", "-b", "mine")
	f.setSessions(sessionIn(wt, live.StatusFinished))

	result, err := f.svc.Cleanup(t.Context(), "s1", CleanupRequest{})
	require.NoError(t, err)

	assert.Equal(t, CleanupResult{Terminal: TerminalNone, Branch: "mine"}, result)
	assert.True(t, branchExists(t, f.repo, "mine"), "only the branch the app made is deleted")
}

func TestCleanupOfDeletedWorktreeFindsRepoByName(t *testing.T) {
	// "my" is a decoy: the main repository of my-app-feat is my-app.
	f := newCleanupFixture(t, "my-app")
	initRepo(t, filepath.Join(f.root, "my"))
	wt := f.appWorktree(t, "feat", filepath.Join(f.root, "my-app-feat"))
	require.NoError(t, os.RemoveAll(wt))
	f.setSessions(sessionIn(wt, live.StatusFinished))

	result, err := f.svc.Cleanup(t.Context(), "s1", CleanupRequest{})
	require.NoError(t, err)

	assert.Equal(t, CleanupResult{Terminal: TerminalNone, Branch: "feat", BranchDeleted: true}, result)
	assert.False(t, branchExists(t, f.repo, "feat"))
	assert.NotContains(t, worktreeList(t, f.repo), "my-app-feat")
}

func TestCleanupRefusesToLoseWork(t *testing.T) {
	for _, tt := range []struct {
		name  string
		setup func(t *testing.T, f *cleanupFixture, wt string)
		want  LostWork
		// branchStays: the worktree no longer has the branch checked out,
		// so it is not deleted.
		branchStays bool
	}{
		{"uncommitted and untracked files", func(t *testing.T, _ *cleanupFixture, wt string) {
			t.Helper()
			require.NoError(t, os.WriteFile(filepath.Join(wt, "a.txt"), []byte("a"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(wt, "b.txt"), []byte("b"), 0o600))
		}, LostWork{Uncommitted: 2}, false},
		{"commits only on the branch", func(t *testing.T, _ *cleanupFixture, wt string) {
			t.Helper()
			gitIn(t, wt, "commit", "-q", "--allow-empty", "-m", "one")
			gitIn(t, wt, "commit", "-q", "--allow-empty", "-m", "two")
		}, LostWork{UnpushedCommits: 2}, false},
		{"commits only on the branch of a deleted folder", func(t *testing.T, _ *cleanupFixture, wt string) {
			t.Helper()
			gitIn(t, wt, "commit", "-q", "--allow-empty", "-m", "one")
			require.NoError(t, os.RemoveAll(wt))
		}, LostWork{UnpushedCommits: 1}, false},
		{"commits on a detached HEAD", func(t *testing.T, _ *cleanupFixture, wt string) {
			t.Helper()
			gitIn(t, wt, "checkout", "-q", "--detach")
			gitIn(t, wt, "commit", "-q", "--allow-empty", "-m", "loose")
		}, LostWork{UnpushedCommits: 1}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newCleanupFixture(t, "app")
			wt := f.appWorktree(t, "x", filepath.Join(f.root, "app-x"))
			tt.setup(t, f, wt)
			f.setSessions(sessionIn(wt, live.StatusIdle))
			before := worktreeList(t, f.repo)

			_, err := f.svc.Cleanup(t.Context(), "s1", CleanupRequest{})

			var lost *LostWorkError
			require.ErrorAs(t, err, &lost)
			require.ErrorIs(t, err, ErrWouldLoseWork)
			assert.Equal(t, tt.want, lost.LostWork)
			assert.Empty(t, f.signaller.sent, "the session runs on")
			assert.Equal(t, before, worktreeList(t, f.repo))
			assert.True(t, branchExists(t, f.repo, "x"))

			_, err = f.svc.Cleanup(t.Context(), "s1", CleanupRequest{Force: true})
			require.NoError(t, err)
			assert.False(t, exists(wt))
			assert.Equal(t, tt.branchStays, branchExists(t, f.repo, "x"), "only the checked-out branch goes")
		})
	}
}

func TestCleanupLosesNothingKeptElsewhere(t *testing.T) {
	for _, tt := range []struct {
		name  string
		setup func(t *testing.T, f *cleanupFixture, wt string)
	}{
		{"commits pushed to a remote", func(t *testing.T, f *cleanupFixture, wt string) {
			t.Helper()
			remote := filepath.Join(tempRoot(t), "remote.git")
			gitIn(t, f.root, "init", "-q", "--bare", remote)
			gitIn(t, f.repo, "remote", "add", "origin", remote)
			gitIn(t, wt, "commit", "-q", "--allow-empty", "-m", "pushed")
			gitIn(t, wt, "push", "-q", "origin", "x")
		}},
		{"commits merged into another branch", func(t *testing.T, f *cleanupFixture, wt string) {
			t.Helper()
			gitIn(t, wt, "commit", "-q", "--allow-empty", "-m", "merged")
			gitIn(t, f.repo, "merge", "-q", "--ff-only", "x")
		}},
		{"ignored files", func(t *testing.T, f *cleanupFixture, wt string) {
			t.Helper()
			require.NoError(t, os.WriteFile(filepath.Join(f.repo, ".git", "info", "exclude"), []byte("build.log\n"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(wt, "build.log"), []byte("x"), 0o600))
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newCleanupFixture(t, "app")
			wt := f.appWorktree(t, "x", filepath.Join(f.root, "app-x"))
			tt.setup(t, f, wt)
			f.setSessions(sessionIn(wt, live.StatusIdle))

			result, err := f.svc.Cleanup(t.Context(), "s1", CleanupRequest{})
			require.NoError(t, err)

			assert.True(t, result.BranchDeleted)
			assert.False(t, exists(wt))
		})
	}
}

func TestCleanupRefusals(t *testing.T) {
	for _, tt := range []struct {
		name  string
		setup func(t *testing.T, f *cleanupFixture) (cwd string, others []live.Session)
		want  error
	}{
		{"main checkout", func(_ *testing.T, f *cleanupFixture) (string, []live.Session) {
			return f.repo, nil
		}, ErrMainCheckout},
		{"subfolder of the main checkout", func(t *testing.T, f *cleanupFixture) (string, []live.Session) {
			t.Helper()
			sub := filepath.Join(f.repo, "pkg")
			require.NoError(t, os.MkdirAll(sub, 0o755))
			return sub, nil
		}, ErrMainCheckout},

		{"folder that is no checkout", func(t *testing.T, f *cleanupFixture) (string, []live.Session) {
			t.Helper()
			dir := filepath.Join(f.root, "plain")
			require.NoError(t, os.MkdirAll(dir, 0o755))
			return dir, nil
		}, ErrNotWorktree},
		{"gone folder of no repository", func(t *testing.T, f *cleanupFixture) (string, []live.Session) {
			t.Helper()
			dir := filepath.Join(f.root, "other-x")
			require.NoError(t, f.svc.records.put(dir, &worktreeRecord{Branch: "x", BranchCreated: true}))
			return dir, nil
		}, ErrNotWorktree},
		{"worktree the app did not make", func(t *testing.T, f *cleanupFixture) (string, []live.Session) {
			t.Helper()
			return f.addWorktree(t, "mine", filepath.Join(f.root, "app-mine")), nil
		}, ErrNotAppWorktree},
		{"another session works there", func(t *testing.T, f *cleanupFixture) (string, []live.Session) {
			t.Helper()
			wt := f.appWorktree(t, "busy", filepath.Join(f.root, "app-busy"))
			other := live.Session{ID: "s2", PID: 2000, Cwd: filepath.Join(wt, "sub"), Status: live.StatusWorking}
			return wt, []live.Session{other}
		}, ErrWorktreeInUse},
		{"another process of the same session works there", func(t *testing.T, f *cleanupFixture) (string, []live.Session) {
			t.Helper()
			wt := f.appWorktree(t, "twice", filepath.Join(f.root, "app-twice"))
			resumed := live.Session{ID: "s1", PID: 2000, Cwd: wt, Status: live.StatusIdle}
			return wt, []live.Session{resumed}
		}, ErrWorktreeInUse},
		{"another session changed files there", func(t *testing.T, f *cleanupFixture) (string, []live.Session) {
			t.Helper()
			wt := f.appWorktree(t, "edited", filepath.Join(f.root, "app-edited"))
			other := live.Session{ID: "s2", PID: 2000, Cwd: f.repo, Status: live.StatusWorking, Work: &work.SessionWork{
				Root:    f.repo,
				Changes: []work.RepoChanges{{Path: wt, Name: "app-edited", OwnFiles: []string{"a.go"}}},
			}}
			return wt, []live.Session{other}
		}, ErrWorktreeInUse},
		{"another session worked in its repository", func(t *testing.T, f *cleanupFixture) (string, []live.Session) {
			t.Helper()
			wt := f.appWorktree(t, "visited", filepath.Join(f.root, "app-visited"))
			other := live.Session{ID: "s2", PID: 2000, Cwd: f.repo, Status: live.StatusWorking, Work: &work.SessionWork{
				Root:  f.repo,
				Repos: []work.RepoRef{{Path: wt, Name: "app-visited", Branch: "visited"}},
			}}
			return wt, []live.Session{other}
		}, ErrWorktreeInUse},
		{"control character in the folder", func(_ *testing.T, f *cleanupFixture) (string, []live.Session) {
			return f.repo + "-\x07", nil
		}, ErrFolderNotPlain},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newCleanupFixture(t, "app")
			cwd, others := tt.setup(t, f)
			f.setSessions(append([]live.Session{sessionIn(cwd, live.StatusIdle)}, others...)...)
			before := worktreeList(t, f.repo)

			_, err := f.svc.Cleanup(t.Context(), "s1", CleanupRequest{Force: true})

			require.ErrorIs(t, err, tt.want)
			assert.Empty(t, f.signaller.sent, "nothing is ended before every check passed")
			assert.Equal(t, before, worktreeList(t, f.repo))
		})
	}
}

func TestCleanupRefusesAnotherPathThanConfirmed(t *testing.T) {
	f := newCleanupFixture(t, "app")
	wt := f.appWorktree(t, "x", filepath.Join(f.root, "app-x"))
	f.setSessions(sessionIn(wt, live.StatusIdle))

	_, err := f.svc.Cleanup(t.Context(), "s1", CleanupRequest{ExpectedPath: filepath.Join(f.root, "app-y")})

	var changed *PathChangedError
	require.ErrorAs(t, err, &changed)
	require.ErrorIs(t, err, ErrPathChanged)
	assert.Equal(t, wt, changed.Path)
	assert.Empty(t, f.signaller.sent)
	assert.True(t, exists(wt))
}

func TestCleanupChecksAFreshScanBeforeRemoving(t *testing.T) {
	f := newCleanupFixture(t, "app")
	wt := f.appWorktree(t, "x", filepath.Join(f.root, "app-x"))
	f.setSessions(sessionIn(wt, live.StatusIdle))
	// A session started in the worktree after the snapshot was taken.
	f.svc.fresh = &fakeSessions{sessions: []live.Session{
		{ID: "new", PID: 3000, Cwd: wt, Status: live.StatusWorking},
	}}

	_, err := f.svc.Cleanup(t.Context(), "s1", CleanupRequest{})

	require.ErrorIs(t, err, ErrWorktreeInUse)
	assert.True(t, exists(wt))
	assert.True(t, branchExists(t, f.repo, "x"))
}

func TestCleanupChecksLostWorkAgainAfterTheSessionEnded(t *testing.T) {
	f := newCleanupFixture(t, "app")
	wt := f.appWorktree(t, "x", filepath.Join(f.root, "app-x"))
	f.setSessions(sessionIn(wt, live.StatusIdle))
	// The session writes a file as it ends.
	f.signaller.onSignal = func() {
		_ = os.WriteFile(filepath.Join(wt, "last.txt"), []byte("x"), 0o600)
	}

	_, err := f.svc.Cleanup(t.Context(), "s1", CleanupRequest{})

	require.ErrorIs(t, err, ErrWouldLoseWork)
	assert.True(t, exists(filepath.Join(wt, "last.txt")))
}

func TestCleanupIgnoresFinishedSessionInWorktree(t *testing.T) {
	f := newCleanupFixture(t, "app")
	wt := f.appWorktree(t, "x", filepath.Join(f.root, "app-x"))
	f.setSessions(
		sessionIn(wt, live.StatusIdle),
		live.Session{ID: "old", PID: 3000, Cwd: wt, Status: live.StatusFinished},
	)

	_, err := f.svc.Cleanup(t.Context(), "s1", CleanupRequest{})
	require.NoError(t, err)
	assert.False(t, exists(wt))
}

func TestCleanupOfWorktreeCreateMade(t *testing.T) {
	isolateGit(t)
	root, dataDir := tempRoot(t), tempRoot(t)
	repo := initRepo(t, filepath.Join(root, "app"))
	newService := func(sessions Sessions) *Service {
		return newTestService(t, Config{
			Sessions:  sessions,
			Launcher:  &fakeLauncher{},
			Worktrees: NewWorktreeRecords(dataDir),
		}, noTTY())
	}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	sessions := &fakeSessions{}
	svc := newService(sessions)
	svc.records.now = func() time.Time { return now }

	created, err := svc.Create(t.Context(), CreateRequest{Folder: repo, Branch: "feat", Terminal: TerminalApp})
	require.NoError(t, err)
	info, err := os.Stat(filepath.Join(dataDir, "live-worktrees.json"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	// The session shows; another one started there a moment ago may
	// not yet.
	sessions.sessions = []live.Session{{ID: "s1", PID: 1000, Cwd: created.Path, Status: live.StatusIdle}}
	_, err = svc.Cleanup(t.Context(), "s1", CleanupRequest{})
	require.ErrorIs(t, err, ErrRecentlyStarted)

	now = now.Add(launchQuiet)
	_, err = svc.Cleanup(t.Context(), "s1", CleanupRequest{})
	require.NoError(t, err)
	assert.False(t, exists(created.Path))
	assert.False(t, branchExists(t, repo, "feat"))

	// A restarted server reads the records from the data dir.
	created, err = svc.Create(t.Context(), CreateRequest{Folder: repo, Branch: "again", Terminal: TerminalApp})
	require.NoError(t, err)
	restarted := newService(&fakeSessions{sessions: []live.Session{{ID: "s2", PID: 2000, Cwd: created.Path, Status: live.StatusIdle}}})
	result, err := restarted.Cleanup(t.Context(), "s2", CleanupRequest{})
	require.NoError(t, err)
	assert.True(t, result.BranchDeleted)
}

func TestCleanupRefusesUnreadableRecords(t *testing.T) {
	isolateGit(t)
	root, dataDir := tempRoot(t), tempRoot(t)
	repo := initRepo(t, filepath.Join(root, "app"))
	wt := filepath.Join(root, "app-x")
	gitIn(t, repo, "worktree", "add", "-q", "-b", "x", wt)
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "live-worktrees.json"), []byte("{not json"), 0o600))
	svc := newTestService(t, Config{
		Sessions:  &fakeSessions{sessions: []live.Session{sessionIn(wt, live.StatusFinished)}},
		Worktrees: NewWorktreeRecords(dataDir),
	}, noTTY())

	_, err := svc.Cleanup(t.Context(), "s1", CleanupRequest{Force: true})

	require.ErrorIs(t, err, ErrRecordsUnreadable)
	assert.True(t, exists(wt))
}

func TestCreateAndCleanupTakeTurnsPerWorktree(t *testing.T) {
	f := newCleanupFixture(t, "app")
	wt := f.appWorktree(t, "x", filepath.Join(f.root, "app-x"))
	f.svc.launcher = &fakeLauncher{}
	done, err := f.svc.records.take(t.Context(), wt)
	require.NoError(t, err)

	// Create waits while another action has the worktree's turn.
	created := make(chan error, 1)
	go func() {
		_, err := f.svc.Create(t.Context(), CreateRequest{Folder: f.repo, Branch: "x", Terminal: TerminalApp})
		created <- err
	}()
	assert.Never(t, func() bool { return len(created) > 0 }, 300*time.Millisecond, 10*time.Millisecond)
	done()
	require.NoError(t, <-created)

	// So does Cleanup; here its folder is gone, so it runs no git before.
	require.NoError(t, os.RemoveAll(wt))
	f.setSessions(sessionIn(wt, live.StatusFinished))
	done, err = f.svc.records.take(t.Context(), wt)
	require.NoError(t, err)
	defer done()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = f.svc.Cleanup(ctx, "s1", CleanupRequest{})
	require.ErrorIs(t, err, context.Canceled)
	_, recorded, err := f.svc.records.get(wt)
	require.NoError(t, err)
	assert.True(t, recorded)
}

func TestMainFromGitFile(t *testing.T) {
	src := filepath.Join(tempRoot(t), "src")
	top := filepath.Join(src, "app-x")
	require.NoError(t, os.MkdirAll(top, 0o755))
	for _, tt := range []struct {
		name, content, want string
		ok                  bool
	}{
		{"absolute", "gitdir: /repos/app/.git/worktrees/app-x\n", "/repos/app", true},
		{"relative", "gitdir: ../app/.git/worktrees/app-x", filepath.Join(src, "app"), true},
		{"submodule", "gitdir: ../app/.git/modules/lib", "", false},
		{"not a gitdir line", "something else", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(filepath.Join(top, ".git"), []byte(tt.content), 0o600))
			got, ok := mainFromGitFile(top)
			assert.Equal(t, tt.ok, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

func firstLine(s string) string {
	for i := range len(s) {
		if s[i] == '\n' {
			return s[:i]
		}
	}
	return s
}

func TestEndedWorktreeFindsTheAppWorktreeAFolderIsIn(t *testing.T) {
	f := newCleanupFixture(t, "app")
	wt := f.appWorktree(t, "feature/x", filepath.Join(f.root, "app-feature-x"))
	sub := filepath.Join(wt, "pkg")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	mine := f.addWorktree(t, "mine", filepath.Join(f.root, "app-mine"))
	gone := filepath.Join(f.root, "app-gone")
	require.NoError(t, f.svc.records.put(gone, &worktreeRecord{Branch: "gone", BranchCreated: true}))

	for _, folder := range []string{wt, sub} {
		got, ok, err := f.svc.EndedWorktree(folder)
		require.NoError(t, err)
		require.True(t, ok, folder)
		assert.Equal(t, AppWorktree{Path: wt, Branch: "feature/x"}, got)
	}
	for _, folder := range []string{f.repo, mine, gone, f.root, "relative/app-feature-x"} {
		_, ok, err := f.svc.EndedWorktree(folder)
		require.NoError(t, err)
		assert.False(t, ok, folder)
	}
}

func TestCleanupEndedRemovesWorktreeAndBranch(t *testing.T) {
	f := newCleanupFixture(t, "app")
	wt := f.appWorktree(t, "feature/x", filepath.Join(f.root, "app-feature-x"))
	sub := filepath.Join(wt, "pkg")
	require.NoError(t, os.MkdirAll(sub, 0o755))

	result, err := f.svc.CleanupEnded(t.Context(), sub, CleanupRequest{ExpectedPath: wt})
	require.NoError(t, err)

	assert.Equal(t, CleanupResult{Terminal: TerminalNone, Branch: "feature/x", BranchDeleted: true}, result)
	assert.Empty(t, f.signaller.sent, "no process to end")
	assert.False(t, exists(wt))
	assert.False(t, branchExists(t, f.repo, "feature/x"))
	_, recorded, err := f.svc.records.get(wt)
	require.NoError(t, err)
	assert.False(t, recorded)
}

func TestCleanupEndedRefusals(t *testing.T) {
	f := newCleanupFixture(t, "app")
	wt := f.appWorktree(t, "busy", filepath.Join(f.root, "app-busy"))
	mine := f.addWorktree(t, "mine", filepath.Join(f.root, "app-mine"))

	_, err := f.svc.CleanupEnded(t.Context(), mine, CleanupRequest{})
	require.ErrorIs(t, err, ErrNotAppWorktree)
	_, err = f.svc.CleanupEnded(t.Context(), "relative/app-busy", CleanupRequest{})
	require.ErrorIs(t, err, ErrFolderNotPlain)
	_, err = f.svc.CleanupEnded(t.Context(), wt, CleanupRequest{ExpectedPath: mine})
	require.ErrorIs(t, err, ErrPathChanged)

	// The session was resumed meanwhile: it is not ended any more.
	f.setSessions(sessionIn(wt, live.StatusIdle))
	_, err = f.svc.CleanupEnded(t.Context(), wt, CleanupRequest{})
	require.ErrorIs(t, err, ErrWorktreeInUse)
	assert.Empty(t, f.signaller.sent, "a running session is never ended from here")

	f.setSessions()
	require.NoError(t, os.WriteFile(filepath.Join(wt, "notes.txt"), []byte("draft"), 0o600))
	_, err = f.svc.CleanupEnded(t.Context(), wt, CleanupRequest{})
	var lost *LostWorkError
	require.ErrorAs(t, err, &lost)
	assert.Equal(t, 1, lost.Uncommitted)
	assert.True(t, exists(wt))

	_, err = f.svc.CleanupEnded(t.Context(), wt, CleanupRequest{Force: true})
	require.NoError(t, err)
	assert.False(t, exists(wt))
}

func TestCleanupCheckForWorkToLoseRunsNoProgramTheRepoNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the planted programs are shell commands")
	}
	f := newCleanupFixture(t, "app")
	require.NoError(t, os.WriteFile(filepath.Join(f.repo, ".gitattributes"), []byte("tracked.txt filter=plain\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(f.repo, "tracked.txt"), []byte("same"), 0o600))
	gitIn(t, f.repo, "add", ".gitattributes", "tracked.txt")
	gitIn(t, f.repo, "commit", "-q", "-m", "tracked")
	wt := f.appWorktree(t, "x", filepath.Join(f.root, "app-x"))
	// The worktree shares the repo's config, which a session may write.
	base := t.TempDir()
	filterRan, monitorRan := filepath.Join(base, "filter-ran"), filepath.Join(base, "monitor-ran")
	hook := filepath.Join(base, "hook.sh")
	require.NoError(t, os.WriteFile(hook, []byte("#!/bin/sh\ntouch '"+monitorRan+"'\n"), 0o700))
	gitIn(t, f.repo, "config", "filter.plain.clean", "touch '"+filterRan+"'; cat")
	gitIn(t, f.repo, "config", "core.fsmonitor", hook)
	// Same content, newer time: git status reads the file to compare.
	later := time.Now().Add(time.Hour)
	require.NoError(t, os.Chtimes(filepath.Join(wt, "tracked.txt"), later, later))

	_, err := f.svc.CleanupEnded(t.Context(), wt, CleanupRequest{ExpectedPath: wt})

	require.NoError(t, err)
	assert.False(t, exists(wt))
	assert.NoFileExists(t, filterRan, "the check ran the repo's clean filter")
	assert.NoFileExists(t, monitorRan, "the check ran the repo's fsmonitor hook")
}

func TestCleanupRefusesARepoWhoseFilterCannotBeTurnedOff(t *testing.T) {
	f := newCleanupFixture(t, "app")
	wt := f.appWorktree(t, "x", filepath.Join(f.root, "app-x"))
	gitIn(t, f.repo, "config", "filter.a=b.clean", "cat")

	_, err := f.svc.CleanupEnded(t.Context(), wt, CleanupRequest{})

	require.ErrorIs(t, err, ErrUnsafeFilter)
	assert.True(t, exists(wt))
}

func TestCleanupRefusesAWorktreeWithAnInitializedSubmoduleEvenWhenForced(t *testing.T) {
	f := newCleanupFixture(t, "app")
	lib := initRepo(t, filepath.Join(f.root, "lib"))
	gitIn(t, f.repo, "-c", "protocol.file.allow=always", "submodule", "add", "-q", lib, "lib")
	gitIn(t, f.repo, "commit", "-q", "-m", "lib")
	wt := f.appWorktree(t, "x", filepath.Join(f.root, "app-x"))
	// Not initialized yet: nothing of it would be lost.
	_, err := f.svc.CleanupEnded(t.Context(), wt, CleanupRequest{})
	require.NoError(t, err)

	wt = f.appWorktree(t, "y", filepath.Join(f.root, "app-y"))
	gitIn(t, wt, "-c", "protocol.file.allow=always", "submodule", "update", "-q", "--init")
	require.NoError(t, os.WriteFile(filepath.Join(wt, "lib", "draft.txt"), []byte("draft"), 0o600))

	_, err = f.svc.CleanupEnded(t.Context(), wt, CleanupRequest{Force: true})

	require.ErrorIs(t, err, ErrSubmodules)
	assert.FileExists(t, filepath.Join(wt, "lib", "draft.txt"))
}
