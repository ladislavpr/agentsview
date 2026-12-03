package lifecycle

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/live"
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
		Roots:    []string{f.root},
		Sessions: &fakeSessions{sessions: sessions},
		Signal:   f.signaller,
	}, noTTY())
	return f
}

// session returns a session with ID s1 working in cwd.
func sessionIn(cwd string, status live.Status) live.Session {
	return live.Session{ID: "s1", PID: 1000, Cwd: cwd, Status: status}
}

// addWorktree adds a worktree of a new branch at path.
func (f *cleanupFixture) addWorktree(t *testing.T, branch, path string) string {
	t.Helper()
	gitIn(t, f.repo, "worktree", "add", "-q", "-b", branch, path)
	return path
}

// setSessions replaces the live snapshot.
func (f *cleanupFixture) setSessions(sessions ...live.Session) {
	f.svc.sessions = &fakeSessions{sessions: sessions}
}

func TestCleanupRemovesWorktreeAndBranch(t *testing.T) {
	f := newCleanupFixture(t, "app")
	wt := f.addWorktree(t, "feature/x", filepath.Join(f.root, "app-feature-x"))
	require.NoError(t, os.WriteFile(filepath.Join(wt, "dirty.txt"), []byte("x"), 0o600))
	f.setSessions(sessionIn(wt, live.StatusIdle))

	result, err := f.svc.Cleanup(t.Context(), "s1")
	require.NoError(t, err)

	assert.Equal(t, CleanupResult{Terminal: TerminalNone, Branch: "feature/x", BranchDeleted: true}, result)
	assert.Equal(t, []Signal{SignalTerm}, f.signaller.sent)
	assert.False(t, exists(wt))
	assert.False(t, branchExists(t, f.repo, "feature/x"))
	assert.Equal(t, "worktree "+f.repo, firstLine(gitIn(t, f.repo, "worktree", "list", "--porcelain")))
	assert.True(t, exists(f.repo))
}

func TestCleanupFromSubfolderOfWorktree(t *testing.T) {
	f := newCleanupFixture(t, "app")
	wt := f.addWorktree(t, "x", filepath.Join(f.root, "app-x"))
	sub := filepath.Join(wt, "pkg")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	f.setSessions(sessionIn(sub, live.StatusFinished))

	result, err := f.svc.Cleanup(t.Context(), "s1")
	require.NoError(t, err)

	assert.True(t, result.BranchDeleted)
	assert.False(t, exists(wt))
	assert.Empty(t, f.signaller.sent, "a finished session is not signalled")
}

func TestCleanupKeepsBranchOfHandMadeWorktree(t *testing.T) {
	f := newCleanupFixture(t, "app")
	wt := f.addWorktree(t, "shared", filepath.Join(f.root, "scratch"))
	f.setSessions(sessionIn(wt, live.StatusFinished))

	result, err := f.svc.Cleanup(t.Context(), "s1")
	require.NoError(t, err)

	assert.Equal(t, CleanupResult{Terminal: TerminalNone, Branch: "shared"}, result)
	assert.False(t, exists(wt))
	assert.True(t, branchExists(t, f.repo, "shared"))
}

func TestCleanupOfDeletedWorktreeFindsRepoByName(t *testing.T) {
	// "my" is a decoy: the main repository of my-app-feat is my-app.
	f := newCleanupFixture(t, "my-app")
	initRepo(t, filepath.Join(f.root, "my"))
	wt := f.addWorktree(t, "feat", filepath.Join(f.root, "my-app-feat"))
	require.NoError(t, os.RemoveAll(wt))
	f.setSessions(sessionIn(wt, live.StatusFinished))

	result, err := f.svc.Cleanup(t.Context(), "s1")
	require.NoError(t, err)

	assert.Equal(t, CleanupResult{Terminal: TerminalNone, Branch: "feat", BranchDeleted: true}, result)
	assert.False(t, branchExists(t, f.repo, "feat"))
	assert.NotContains(t, gitIn(t, f.repo, "worktree", "list", "--porcelain"), "my-app-feat")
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
		{"worktree outside the roots", func(t *testing.T, f *cleanupFixture) (string, []live.Session) {
			t.Helper()
			return f.addWorktree(t, "out", filepath.Join(tempRoot(t), "app-out")), nil
		}, ErrOutsideRoots},
		{"folder that is no checkout", func(t *testing.T, f *cleanupFixture) (string, []live.Session) {
			t.Helper()
			dir := filepath.Join(f.root, "plain")
			require.NoError(t, os.MkdirAll(dir, 0o755))
			return dir, nil
		}, ErrNotWorktree},
		{"gone folder of no repository", func(_ *testing.T, f *cleanupFixture) (string, []live.Session) {
			return filepath.Join(f.root, "other-x"), nil
		}, ErrNotWorktree},
		{"another session works there", func(t *testing.T, f *cleanupFixture) (string, []live.Session) {
			t.Helper()
			wt := f.addWorktree(t, "busy", filepath.Join(f.root, "app-busy"))
			other := live.Session{ID: "s2", PID: 2000, Cwd: filepath.Join(wt, "sub"), Status: live.StatusWorking}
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
			before := gitIn(t, f.repo, "worktree", "list", "--porcelain")

			_, err := f.svc.Cleanup(t.Context(), "s1")

			require.ErrorIs(t, err, tt.want)
			assert.Empty(t, f.signaller.sent, "nothing is ended before every check passed")
			assert.Equal(t, before, gitIn(t, f.repo, "worktree", "list", "--porcelain"))
		})
	}
}

func TestCleanupIgnoresFinishedSessionInWorktree(t *testing.T) {
	f := newCleanupFixture(t, "app")
	wt := f.addWorktree(t, "x", filepath.Join(f.root, "app-x"))
	f.setSessions(
		sessionIn(wt, live.StatusIdle),
		live.Session{ID: "old", PID: 3000, Cwd: wt, Status: live.StatusFinished},
	)

	_, err := f.svc.Cleanup(t.Context(), "s1")
	require.NoError(t, err)
	assert.False(t, exists(wt))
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
