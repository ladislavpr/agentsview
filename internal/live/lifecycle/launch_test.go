package lifecycle

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidBranchName(t *testing.T) {
	for _, tt := range []struct {
		name string
		want bool
	}{
		{"feature/login", true},
		{"ORB-1234-fix_it", true},
		{"v1.2", true},
		{"a/b/c", true},
		{"", false},
		{"HEAD", false},
		{"-x", false},
		{"/x", false},
		{"x/", false},
		{"a//b", false},
		{"a..b", false},
		{".x", false},
		{"a/.b", false},
		{"x.lock", false},
		{"a.lock/b", false},
		{"x.", false},
		{"a b", false},
		{"a;rm", false},
		{"a$(x)", false},
		{"a@{1}", false},
		{"a~1", false},
		{"a^", false},
		{"a:b", false},
		{"a\\b", false},
		{"ä", false},
		{"a\nb", false},
		{strings.Repeat("a", 200), true},
		{strings.Repeat("a", 201), false},
	} {
		assert.Equal(t, tt.want, ValidBranchName(tt.name), "%q", tt.name)
	}
}

func TestParseWorktrees(t *testing.T) {
	out := "worktree /src/app\nHEAD 1111\nbranch refs/heads/main\n\n" +
		"worktree /src/app-feature-x\nHEAD 2222\nbranch refs/heads/feature/x\n\n" +
		"worktree /src/app-detached\nHEAD 3333\ndetached\n\n"
	assert.Equal(t, []worktree{
		{path: "/src/app", branch: "refs/heads/main"},
		{path: "/src/app-feature-x", branch: "refs/heads/feature/x"},
		{path: "/src/app-detached"},
	}, parseWorktrees(out))
}

func TestLaunchPlanShellCommand(t *testing.T) {
	plan := LaunchPlan{Argv: []string{"/opt/homebrew/bin/tmux", "new-session", "-s", "app", "-c", "/src/it's here", "claude"}}
	assert.Equal(t, `/opt/homebrew/bin/tmux new-session -s app -c '/src/it'\''s here' claude`, plan.ShellCommand())
}

// createFixture is a root with one repository, "app".
type createFixture struct {
	root, repo string
	rec        *recorder
	launcher   *fakeLauncher
	svc        *Service
}

func newCreateFixture(t *testing.T, cfg Config) *createFixture {
	t.Helper()
	isolateGit(t)
	f := &createFixture{root: tempRoot(t), rec: &recorder{}, launcher: &fakeLauncher{id: "term-1"}}
	f.repo = initRepo(t, filepath.Join(f.root, "app"))
	cfg.Launcher = f.launcher
	f.svc = newTestService(t, cfg, f.rec)
	return f
}

func TestCreateInRepository(t *testing.T) {
	f := newCreateFixture(t, Config{})

	created, err := f.svc.Create(t.Context(), CreateRequest{Folder: f.repo, Terminal: TerminalApp, App: "terminal-app"})
	require.NoError(t, err)

	assert.Equal(t, Created{Path: f.repo, TerminalID: "term-1"}, created)
	assert.Equal(t, []LaunchPlan{{Terminal: TerminalApp, App: "terminal-app", Cwd: f.repo, Argv: []string{"claude"}, Title: "app"}}, f.launcher.plans)
	assert.Empty(t, f.rec.called("git "+"-C "+f.repo+" worktree"))
}

func TestCreateNewBranchWorktree(t *testing.T) {
	f := newCreateFixture(t, Config{})

	created, err := f.svc.Create(t.Context(), CreateRequest{Folder: f.repo, Branch: "feature/login", Terminal: TerminalBuiltin})
	require.NoError(t, err)

	want := filepath.Join(f.root, "app-feature-login")
	assert.Equal(t, Created{Path: want, WorktreeCreated: true, TerminalID: "term-1"}, created)
	assert.Equal(t, "feature/login", gitIn(t, want, "rev-parse", "--abbrev-ref", "HEAD"))
	require.Len(t, f.launcher.plans, 1)
	assert.Equal(t, LaunchPlan{Terminal: TerminalBuiltin, Cwd: want, Argv: []string{"claude"}, Title: "app-feature-login"}, f.launcher.plans[0])
}

func TestCreateFromBaseBranch(t *testing.T) {
	f := newCreateFixture(t, Config{})
	gitIn(t, f.repo, "branch", "release")
	gitIn(t, f.repo, "checkout", "-q", "release")
	gitIn(t, f.repo, "commit", "-q", "--allow-empty", "-m", "on release")
	gitIn(t, f.repo, "checkout", "-q", "main")

	created, err := f.svc.Create(t.Context(), CreateRequest{Folder: f.repo, Branch: "hotfix", BaseBranch: "release", Terminal: TerminalApp})
	require.NoError(t, err)

	assert.Equal(t, gitIn(t, f.repo, "rev-parse", "release"), gitIn(t, created.Path, "rev-parse", "HEAD"))
	assert.NotEqual(t, gitIn(t, f.repo, "rev-parse", "main"), gitIn(t, created.Path, "rev-parse", "HEAD"))
}

func TestCreateChecksOutExistingBranch(t *testing.T) {
	f := newCreateFixture(t, Config{})
	gitIn(t, f.repo, "branch", "existing")

	created, err := f.svc.Create(t.Context(), CreateRequest{Folder: f.repo, Branch: "existing", Terminal: TerminalApp})
	require.NoError(t, err)

	assert.True(t, created.WorktreeCreated)
	assert.Equal(t, "existing", gitIn(t, created.Path, "rev-parse", "--abbrev-ref", "HEAD"))
}

func TestCreateReusesBranchWorktree(t *testing.T) {
	f := newCreateFixture(t, Config{})
	path := filepath.Join(f.root, "app-feature-x")
	gitIn(t, f.repo, "worktree", "add", "-q", "-b", "feature/x", path)

	created, err := f.svc.Create(t.Context(), CreateRequest{Folder: f.repo, Branch: "feature/x", Terminal: TerminalApp})
	require.NoError(t, err)

	assert.Equal(t, Created{Path: path, TerminalID: "term-1"}, created)
	for _, call := range f.rec.called("git") {
		assert.NotContains(t, call, "worktree add")
	}
}

func TestCreateRefusesTakenFolder(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T, f *createFixture, path string){
		"plain folder": func(t *testing.T, _ *createFixture, path string) {
			t.Helper()
			require.NoError(t, os.MkdirAll(path, 0o755))
		},
		// feature-x and feature/x share a folder name.
		"worktree of another branch": func(t *testing.T, f *createFixture, path string) {
			t.Helper()
			gitIn(t, f.repo, "worktree", "add", "-q", "-b", "feature-x", path)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCreateFixture(t, Config{})
			setup(t, f, filepath.Join(f.root, "app-feature-x"))

			_, err := f.svc.Create(t.Context(), CreateRequest{Folder: f.repo, Branch: "feature/x", Terminal: TerminalApp})

			require.ErrorIs(t, err, ErrPathTaken)
			assert.Empty(t, f.launcher.plans)
			assert.False(t, branchExists(t, f.repo, "feature/x"))
		})
	}
}

func TestCreateInWorktreeBase(t *testing.T) {
	base := tempRoot(t)
	f := newCreateFixture(t, Config{WorktreeBase: base})

	created, err := f.svc.Create(t.Context(), CreateRequest{Folder: f.repo, Branch: "x", Terminal: TerminalApp})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(base, "app-x"), created.Path)
	assert.True(t, exists(filepath.Join(base, "app-x", ".git")))
}

func TestCreateInAnyFolder(t *testing.T) {
	f := newCreateFixture(t, Config{})
	plain := filepath.Join(tempRoot(t), "notes")
	require.NoError(t, os.MkdirAll(plain, 0o755))

	created, err := f.svc.Create(t.Context(), CreateRequest{Folder: plain, Terminal: TerminalBuiltin})
	require.NoError(t, err)

	assert.Equal(t, Created{Path: plain, TerminalID: "term-1"}, created)
	assert.Equal(t, []LaunchPlan{{Terminal: TerminalBuiltin, Cwd: plain, Argv: []string{"claude"}, Title: "notes"}}, f.launcher.plans)
}

func TestCreateExpandsHome(t *testing.T) {
	f := newCreateFixture(t, Config{})
	require.NoError(t, os.MkdirAll(filepath.Join(f.svc.home, "code"), 0o755))

	created, err := f.svc.Create(t.Context(), CreateRequest{Folder: "~/code", Terminal: TerminalApp})
	require.NoError(t, err)

	assert.Equal(t, canonical(filepath.Join(f.svc.home, "code")), created.Path)
}

func TestCreateBranchFromASubfolderUsesTheRepository(t *testing.T) {
	f := newCreateFixture(t, Config{})
	sub := filepath.Join(f.repo, "pkg")
	require.NoError(t, os.MkdirAll(sub, 0o755))

	created, err := f.svc.Create(t.Context(), CreateRequest{Folder: sub, Branch: "feat", Terminal: TerminalApp})
	require.NoError(t, err)

	assert.Equal(t, filepath.Join(f.root, "app-feat"), created.Path)
	assert.True(t, created.WorktreeCreated)
}

func TestCreateRefusesBadFolder(t *testing.T) {
	for _, tt := range []struct {
		name   string
		path   func(f *createFixture) string
		branch string
		want   error
	}{
		{"missing folder", func(f *createFixture) string { return filepath.Join(f.root, "missing") }, "", ErrNotFolder},
		{"a file", func(f *createFixture) string {
			file := filepath.Join(f.root, "file.txt")
			require.NoError(t, os.WriteFile(file, nil, 0o600))
			return file
		}, "", ErrNotFolder},
		{"branch outside a repository", func(f *createFixture) string {
			dir := filepath.Join(f.root, "plain")
			require.NoError(t, os.MkdirAll(dir, 0o755))
			return dir
		}, "b", ErrNotRepo},
		{"relative path", func(*createFixture) string { return "app" }, "", ErrFolderNotPlain},
		{"control character", func(f *createFixture) string { return f.repo + "\x1b[2J" }, "", ErrFolderNotPlain},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newCreateFixture(t, Config{})
			_, err := f.svc.Create(t.Context(), CreateRequest{Folder: tt.path(f), Branch: tt.branch, Terminal: TerminalApp})
			require.ErrorIs(t, err, tt.want)
			assert.Empty(t, f.launcher.plans)
			assert.Empty(t, f.rec.called("git "+"-C "+f.repo+" worktree"))
		})
	}
}

func TestCreateValidatesRequestBeforeRunningAnything(t *testing.T) {
	for _, tt := range []struct {
		name string
		req  CreateRequest
		want error
	}{
		{"no terminal", CreateRequest{}, ErrInvalidTerminal},
		{"unknown terminal", CreateRequest{Terminal: "iterm"}, ErrInvalidTerminal},
		{"built-in terminal with an app", CreateRequest{Terminal: TerminalBuiltin, App: "iterm"}, ErrInvalidTerminal},
		{"bad branch", CreateRequest{Terminal: TerminalApp, Branch: "x;rm -rf ~"}, ErrInvalidBranch},
		{"branch as option", CreateRequest{Terminal: TerminalApp, Branch: "--orphan"}, ErrInvalidBranch},
		{"bad base", CreateRequest{Terminal: TerminalApp, Branch: "x", BaseBranch: "-c"}, ErrInvalidBranch},
		{"base without branch", CreateRequest{Terminal: TerminalApp, BaseBranch: "main"}, ErrBaseWithoutBranch},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec := &recorder{}
			launcher := &fakeLauncher{}
			svc := newTestService(t, Config{Launcher: launcher}, rec)
			tt.req.Folder = filepath.Join(svc.home, "app")

			_, err := svc.Create(t.Context(), tt.req)

			require.ErrorIs(t, err, tt.want)
			assert.Empty(t, rec.calls)
			assert.Empty(t, launcher.plans)
		})
	}
}

func TestCreateInTmux(t *testing.T) {
	ask := func(name string) string { return "tmux display-message -p -t =" + name + ": #{session_path}" }
	for _, tt := range []struct {
		name        string
		repoName    string
		running     bool
		wantSession string
	}{
		{"new session named after the repository", "my.app", false, "my_app"},
		{"new session of a plain name", "app", false, "app"},
		{"window in a running session", "app", true, "app"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			isolateGit(t)
			root := tempRoot(t)
			repo := initRepo(t, filepath.Join(root, tt.repoName))
			rec := &recorder{handle: func(name string, args []string) ([]byte, error) {
				if name == "tmux" && args[0] == "display-message" && tt.running {
					return []byte(repo + "\n"), nil
				}
				if name == "tmux" && args[0] == "new-window" {
					return nil, nil
				}
				return nil, &exec.ExitError{}
			}}
			launcher := &fakeLauncher{}
			svc := newTestService(t, Config{Launcher: launcher}, rec)

			created, err := svc.Create(t.Context(), CreateRequest{Folder: repo, Terminal: TerminalApp, Tmux: true})
			require.NoError(t, err)

			assert.Equal(t, tt.wantSession, created.TmuxSession)
			assert.Equal(t, tt.running, created.TmuxWindow)
			if tt.running {
				assert.Equal(t, []string{
					ask("app"),
					"tmux new-window -t =app: -c " + repo + " claude",
				}, rec.called("tmux"))
				assert.Empty(t, launcher.plans)
				return
			}
			assert.Equal(t, []string{ask(tt.wantSession)}, rec.called("tmux"))
			require.Len(t, launcher.plans, 1)
			assert.Equal(t, []string{"tmux", "new-session", "-s", tt.wantSession, "-c", repo, "claude"}, launcher.plans[0].Argv)
			assert.Equal(t, repo, launcher.plans[0].Cwd)
		})
	}
}

func TestCreateRecordsTheWorktreesItMakes(t *testing.T) {
	f := newCreateFixture(t, Config{})
	gitIn(t, f.repo, "branch", "existing")
	byHand := filepath.Join(f.root, "app-by-hand")
	gitIn(t, f.repo, "worktree", "add", "-q", "-b", "by-hand", byHand)

	for _, tt := range []struct {
		branch string
		want   *worktreeRecord
	}{
		{"fresh", &worktreeRecord{Branch: "fresh", BranchCreated: true}},
		{"existing", &worktreeRecord{Branch: "existing"}},
		{"by-hand", nil},
	} {
		created, err := f.svc.Create(t.Context(), CreateRequest{Folder: f.repo, Branch: tt.branch, Terminal: TerminalApp})
		require.NoError(t, err, tt.branch)
		rec, ok, err := f.svc.records.get(created.Path)
		require.NoError(t, err)
		if tt.want == nil {
			assert.False(t, ok, "a worktree made by hand is not the app's")
			continue
		}
		assert.Equal(t, *tt.want, rec, tt.branch)
	}
}

func TestCreateRefusesBaseForExistingBranch(t *testing.T) {
	f := newCreateFixture(t, Config{})
	gitIn(t, f.repo, "branch", "existing")

	_, err := f.svc.Create(t.Context(), CreateRequest{Folder: f.repo, Branch: "existing", BaseBranch: "main", Terminal: TerminalApp})

	require.ErrorIs(t, err, ErrBranchExists)
	assert.False(t, exists(filepath.Join(f.root, "app-existing")))
	assert.Empty(t, f.launcher.plans)
	_, ok, err := f.svc.records.get(filepath.Join(f.root, "app-existing"))
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestCreateRefusesBranchCheckedOutElsewhere(t *testing.T) {
	f := newCreateFixture(t, Config{})

	_, err := f.svc.Create(t.Context(), CreateRequest{Folder: f.repo, Branch: "main", Terminal: TerminalApp})

	require.ErrorIs(t, err, ErrBranchCheckedOut)
	assert.Empty(t, f.launcher.plans)
	_, ok, err := f.svc.records.get(filepath.Join(f.root, "app-main"))
	require.NoError(t, err)
	assert.False(t, ok, "nothing was made, so nothing is recorded")
}

func TestGitUserError(t *testing.T) {
	for _, tt := range []struct {
		stderr string
		want   error
	}{
		{"fatal: 'main' is already used by worktree at '/src/app'\n", ErrBranchCheckedOut},
		{"fatal: 'main' is already checked out at '/src/app'\n", ErrBranchCheckedOut},
		{"fatal: working trees containing submodules cannot be moved or removed\n", ErrSubmodules},
		{"fatal: not a git repository\n", nil},
	} {
		assert.Equal(t, tt.want, gitUserError(tt.stderr), tt.stderr)
	}
}

func TestCreateInTmuxKeepsOutOfAnotherFoldersSessionOfTheSameName(t *testing.T) {
	isolateGit(t)
	root := tempRoot(t)
	repo := initRepo(t, filepath.Join(root, "web", "src"))
	elsewhere := filepath.Join(root, "api", "src")
	rec := &recorder{handle: func(name string, args []string) ([]byte, error) {
		if name == "tmux" && args[0] == "display-message" && args[3] == "=src:" {
			return []byte(elsewhere + "\n"), nil
		}
		return nil, &exec.ExitError{}
	}}
	launcher := &fakeLauncher{}
	svc := newTestService(t, Config{Launcher: launcher}, rec)

	created, err := svc.Create(t.Context(), CreateRequest{Folder: repo, Terminal: TerminalApp, Tmux: true})
	require.NoError(t, err)

	assert.Regexp(t, `^src-[0-9a-f]{6}$`, created.TmuxSession)
	assert.False(t, created.TmuxWindow)
	require.Len(t, launcher.plans, 1)
	assert.Equal(t, []string{"tmux", "new-session", "-s", created.TmuxSession, "-c", repo, "claude"}, launcher.plans[0].Argv)
	// The same folder gets the same name next time.
	again, _ := svc.tmuxSessionFor(t.Context(), repo, func(p string) bool { return samePath(p, repo) })
	assert.Equal(t, created.TmuxSession, again)
}

func TestCreateInTmuxPutsABranchSessionInTheRepositorysSession(t *testing.T) {
	f := newCreateFixture(t, Config{})
	// tmux sessions by name, and the folder each was started in.
	running := map[string]string{}
	f.rec.handle = func(name string, args []string) ([]byte, error) {
		switch {
		case name == "tmux" && args[0] == "display-message":
			if path, ok := running[strings.TrimSuffix(strings.TrimPrefix(args[3], "="), ":")]; ok {
				return []byte(path + "\n"), nil
			}
		case name == "tmux" && args[0] == "new-window":
			return nil, nil
		}
		return nil, &exec.ExitError{}
	}

	first, err := f.svc.Create(t.Context(), CreateRequest{Folder: f.repo, Branch: "one", Terminal: TerminalApp, Tmux: true})
	require.NoError(t, err)
	require.Equal(t, "app", first.TmuxSession)
	require.False(t, first.TmuxWindow)
	// The session runs in the first branch's worktree, not the repository.
	running["app"] = first.Path

	second, err := f.svc.Create(t.Context(), CreateRequest{Folder: f.repo, Branch: "two", Terminal: TerminalApp, Tmux: true})
	require.NoError(t, err)

	assert.Equal(t, "app", second.TmuxSession)
	assert.True(t, second.TmuxWindow)
	assert.Contains(t, f.rec.called("tmux"), "tmux new-window -t =app: -c "+second.Path+" claude")
	assert.Len(t, f.launcher.plans, 1, "the second branch opens no terminal of its own")
}
