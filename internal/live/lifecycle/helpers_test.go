package lifecycle

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/live"
)

// fakeSessions serves a fixed snapshot.
type fakeSessions struct{ sessions []live.Session }

func (f *fakeSessions) Snapshot(context.Context) (live.Snapshot, error) {
	return live.Snapshot{Sessions: f.sessions}, nil
}

// recorder runs commands through handle and records each call as
// "name arg arg ...". Real git is run for "git"; tests answer ps and tmux.
type recorder struct {
	mu     sync.Mutex
	calls  []string
	handle func(name string, args []string) ([]byte, error)
}

func (r *recorder) run(ctx context.Context, name string, args ...string) ([]byte, error) {
	r.mu.Lock()
	r.calls = append(r.calls, strings.Join(append([]string{name}, args...), " "))
	r.mu.Unlock()
	if name == "git" {
		return exec.CommandContext(ctx, name, args...).Output()
	}
	if r.handle == nil {
		return nil, &exec.ExitError{}
	}
	return r.handle(name, args)
}

// called returns the recorded calls whose command is name.
func (r *recorder) called(name string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, c := range r.calls {
		if c == name || strings.HasPrefix(c, name+" ") {
			out = append(out, c)
		}
	}
	return out
}

// fakeLauncher records the plans it is asked to open.
type fakeLauncher struct {
	plans []LaunchPlan
	id    string
}

func (f *fakeLauncher) Launch(_ context.Context, plan LaunchPlan) (Launched, error) {
	f.plans = append(f.plans, plan)
	return Launched{TerminalID: f.id}, nil
}

// fakeCloser records the tabs it is asked to close.
type fakeCloser struct{ targets []TerminalTarget }

func (f *fakeCloser) CloseTerminal(_ context.Context, t TerminalTarget) (bool, error) {
	f.targets = append(f.targets, t)
	return true, nil
}

// scriptedChecker answers Identify from a script: whether the process is
// claude, and its start time ("t0" unless starts says otherwise). The last
// answer repeats.
type scriptedChecker struct {
	answers []bool
	starts  []string
	asked   int
}

func (c *scriptedChecker) Identify(context.Context, int) (Process, error) {
	i := c.asked
	c.asked++
	start := "t0"
	if len(c.starts) > 0 {
		start = c.starts[min(i, len(c.starts)-1)]
	}
	return Process{Claude: c.answers[min(i, len(c.answers)-1)], Start: start}, nil
}

// exitStatus is a command's failure with an exit status.
type exitStatus int

func (e exitStatus) Error() string { return "exit status " + strconv.Itoa(int(e)) }
func (e exitStatus) ExitCode() int { return int(e) }

// recordingSignaller records signals and returns err for each; onSignal,
// when set, runs as each arrives.
type recordingSignaller struct {
	sent     []Signal
	err      map[Signal]error
	onSignal func()
}

func (s *recordingSignaller) Signal(_ int, sig Signal) error {
	s.sent = append(s.sent, sig)
	if s.onSignal != nil {
		s.onSignal()
	}
	return s.err[sig]
}

// isolateGit keeps git away from the user's and system configuration and
// gives commits a fixed identity.
func isolateGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	global := filepath.Join(t.TempDir(), "gitconfig")
	require.NoError(t, os.WriteFile(global, nil, 0o600))
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
}

// gitIn runs git in dir and returns its trimmed output.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

// initRepo creates a repository with one commit on main at dir.
func initRepo(t *testing.T, dir string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	gitIn(t, dir, "init", "-q", "-b", "main")
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
	return dir
}

// branchExists reports whether repo has the local branch.
func branchExists(t *testing.T, repo, branch string) bool {
	t.Helper()
	err := exec.CommandContext(t.Context(), "git", "-C", repo, "show-ref", "--verify", "--quiet", "refs/heads/"+branch).Run()
	return err == nil
}

// tempRoot returns a temporary folder with symbolic links resolved, as
// the package reports paths.
func tempRoot(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	return dir
}

// newTestService returns a Service on rec with instant waits.
func newTestService(t *testing.T, cfg Config, rec *recorder) *Service {
	t.Helper()
	if cfg.Home == "" {
		cfg.Home = tempRoot(t)
	}
	if cfg.Sessions == nil {
		cfg.Sessions = &fakeSessions{}
	}
	cfg.Run = rec.run
	cfg.TmuxBin = "tmux"
	if cfg.Processes == nil {
		cfg.Processes = &scriptedChecker{answers: []bool{true, false}}
	}
	if cfg.Signal == nil {
		cfg.Signal = &recordingSignaller{}
	}
	s, err := New(cfg)
	require.NoError(t, err)
	s.ender.sleep = func(context.Context, time.Duration) error { return nil }
	return s
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
