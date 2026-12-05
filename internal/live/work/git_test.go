package work

import (
	"context"
	"encoding/json/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/testutil"
)

// realGit runs the real git and counts its calls.
type realGit struct {
	mu    sync.Mutex
	calls int
	run   Runner
}

func newRealGit(t *testing.T) *realGit {
	t.Helper()
	testutil.IsolateGit(t)
	return &realGit{run: execRunner(findBinary("git"))}
}

func (r *realGit) runner(ctx context.Context, dir string, args ...string) ([]byte, error) {
	r.mu.Lock()
	r.calls++
	r.mu.Unlock()
	return r.run(ctx, dir, args...)
}

func (r *realGit) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %s: %s", strings.Join(args, " "), out)
}

func commitFile(t *testing.T, repo, name string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(repo, name), []byte(name), 0o600))
	gitIn(t, repo, "add", name)
	gitIn(t, repo, "commit", "-qm", name)
}

// newRepo creates a repo with a commit on main and two more on feature.
func newRepo(t *testing.T) string {
	t.Helper()
	repo := filepath.Join(tempBase(t), "repo")
	require.NoError(t, os.Mkdir(repo, 0o755))
	gitIn(t, repo, "init", "-q", "-b", "main")
	commitFile(t, repo, "base")
	gitIn(t, repo, "checkout", "-qb", "feature")
	commitFile(t, repo, "one")
	commitFile(t, repo, "two")
	return repo
}

func TestCountCommitsNotIn(t *testing.T) {
	git := newRealGit(t)
	repo := newRepo(t)
	g := newGitInfo(git.runner, nil, time.Now)

	assert.Equal(t, new(2), g.countCommitsNotIn(t.Context(), repo, "feature", "main"))
	assert.Equal(t, new(0), g.countCommitsNotIn(t.Context(), repo, "feature", "feature"))
	// A ref git does not have here: it cannot tell.
	assert.Nil(t, g.countCommitsNotIn(t.Context(), repo, "feature", "origin/HEAD"))
	assert.Nil(t, g.countCommitsNotIn(t.Context(), repo, "gone", "main"))
}

func TestReadChangedFilesListsEveryKindOfChange(t *testing.T) {
	git := newRealGit(t)
	repo := filepath.Join(tempBase(t), "repo")
	require.NoError(t, os.Mkdir(repo, 0o755))
	gitIn(t, repo, "init", "-q", "-b", "main")
	for _, name := range []string{"kept.ts", "edited.ts", "staged.ts", "old name.ts"} {
		require.NoError(t, os.WriteFile(filepath.Join(repo, name), []byte(name), 0o600))
	}
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-qm", "base")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "edited.ts"), []byte("changed"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "staged.ts"), []byte("changed"), 0o600))
	gitIn(t, repo, "add", "staged.ts")
	gitIn(t, repo, "mv", "old name.ts", "new name.ts")
	require.NoError(t, os.Mkdir(filepath.Join(repo, "new-dir"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "new-dir", "untracked.ts"), []byte("new"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "untracked.ts"), []byte("new"), 0o600))
	g := newGitInfo(git.runner, nil, time.Now)

	got := g.readChangedFiles(t.Context(), repo)

	require.True(t, got.ok)
	sep := string(filepath.Separator)
	assert.ElementsMatch(t, []string{
		filepath.Join(repo, "edited.ts"),
		// A rename is a deletion and an addition (gitsafe.StatusArgs).
		filepath.Join(repo, "old name.ts"),
		filepath.Join(repo, "new name.ts"),
		filepath.Join(repo, "new-dir") + sep,
		filepath.Join(repo, "staged.ts"),
		filepath.Join(repo, "untracked.ts"),
	}, got.files)

	assert.False(t, g.readChangedFiles(t.Context(), tempBase(t)).ok, "outside a repo")
}

func TestReadChangedFilesNeverRunsAPlantedFSMonitor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the planted hook is a shell script")
	}
	git := newRealGit(t)
	base := tempBase(t)
	repo := filepath.Join(base, "repo")
	require.NoError(t, os.Mkdir(repo, 0o755))
	gitIn(t, repo, "init", "-q", "-b", "main")
	commitFile(t, repo, "base")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "edited.ts"), []byte("new"), 0o600))
	// A folder named in a transcript may hold a repo whose config came
	// from somewhere else, such as an unpacked archive.
	marker := filepath.Join(base, "ran")
	hook := filepath.Join(base, "hook.sh")
	require.NoError(t, os.WriteFile(hook, []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0o700))
	gitIn(t, repo, "config", "core.fsmonitor", hook)
	g := newGitInfo(git.runner, nil, time.Now)

	got := g.readChangedFiles(t.Context(), repo)

	require.True(t, got.ok)
	assert.Equal(t, []string{filepath.Join(repo, "edited.ts")}, got.files)
	assert.NoFileExists(t, marker, "git status ran the repo's fsmonitor hook")
}

func TestReadChangedFilesNeverRunsAPlantedFilterDriver(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the planted drivers are shell commands")
	}
	git := newRealGit(t)
	base := tempBase(t)
	repo := filepath.Join(base, "repo")
	require.NoError(t, os.Mkdir(repo, 0o755))
	gitIn(t, repo, "init", "-q", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".gitattributes"),
		[]byte("cleaned.ts filter=plain\nprocessed.ts filter=a.dotted.name\nunnamed.ts filter=\n"), 0o600))
	gitIn(t, repo, "add", ".gitattributes")
	commitFile(t, repo, "cleaned.ts")
	commitFile(t, repo, "processed.ts")
	commitFile(t, repo, "unnamed.ts")
	// A file whose size is unchanged but whose time is not is read
	// through its driver to compare: git status would run each.
	later := time.Now().Add(time.Hour)
	for _, name := range []string{"cleaned.ts", "processed.ts", "unnamed.ts"} {
		require.NoError(t, os.Chtimes(filepath.Join(repo, name), later, later))
	}
	commitFile(t, repo, "base")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "base"), []byte("edited"), 0o600))
	cleanMarker := filepath.Join(base, "clean-ran")
	processMarker := filepath.Join(base, "process-ran")
	gitIn(t, repo, "config", "filter.plain.clean", "touch '"+cleanMarker+"'; cat")
	gitIn(t, repo, "config", "filter.a.dotted.name.process", "touch '"+processMarker+"'")
	gitIn(t, repo, "config", "filter.a.dotted.name.required", "true")
	unnamedMarker := filepath.Join(base, "unnamed-ran")
	gitIn(t, repo, "config", "filter..clean", "touch '"+unnamedMarker+"'; cat")
	g := newGitInfo(git.runner, nil, time.Now)

	got := g.readChangedFiles(t.Context(), repo)

	require.True(t, got.ok)
	assert.Equal(t, []string{filepath.Join(repo, "base")}, got.files)
	assert.NoFileExists(t, cleanMarker, "git status ran the repo's clean filter")
	assert.NoFileExists(t, processMarker, "git status ran the repo's process filter")
	assert.NoFileExists(t, unnamedMarker, "git status ran the repo's unnamed filter")

	// Control: a plain git status runs them, so the test can fail. The
	// process driver's failure stops git, so it runs on its own.
	_ = exec.CommandContext(t.Context(), "git", "-C", repo, "status", "--porcelain").Run()
	assert.FileExists(t, processMarker)
	_ = exec.CommandContext(t.Context(), "git", "-C", repo,
		"-c", "filter.a.dotted.name.process=", "-c", "filter.a.dotted.name.required=false", "status", "--porcelain").Run()
	assert.FileExists(t, cleanMarker)
	assert.FileExists(t, unnamedMarker)
}

func TestReadChangedFilesNeverRunsAFilterDriverOfASubmodule(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the planted driver is a shell command")
	}
	git := newRealGit(t)
	base := tempBase(t)
	lib := filepath.Join(base, "lib")
	require.NoError(t, os.Mkdir(lib, 0o755))
	gitIn(t, lib, "init", "-q", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(lib, ".gitattributes"), []byte("cleaned.ts filter=plain\n"), 0o600))
	gitIn(t, lib, "add", ".gitattributes")
	commitFile(t, lib, "cleaned.ts")
	repo := filepath.Join(base, "repo")
	require.NoError(t, os.Mkdir(repo, 0o755))
	gitIn(t, repo, "init", "-q", "-b", "main")
	commitFile(t, repo, "base")
	gitIn(t, repo, "-c", "protocol.file.allow=always", "submodule", "add", "-q", lib, "lib")
	gitIn(t, repo, "commit", "-qm", "lib")
	sub := filepath.Join(repo, "lib")
	marker := filepath.Join(base, "ran")
	gitIn(t, sub, "config", "filter.plain.clean", "touch '"+marker+"'; cat")
	later := time.Now().Add(time.Hour)
	require.NoError(t, os.Chtimes(filepath.Join(sub, "cleaned.ts"), later, later))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "base"), []byte("edited"), 0o600))
	g := newGitInfo(git.runner, nil, time.Now)

	got := g.readChangedFiles(t.Context(), repo)

	require.True(t, got.ok)
	assert.Equal(t, []string{filepath.Join(repo, "base")}, got.files)
	assert.NoFileExists(t, marker, "git status ran the submodule's clean filter")
}

func TestFiltersOffKeepsTheUsersOwnDrivers(t *testing.T) {
	git := newRealGit(t)
	repo := newRepo(t)
	// Git LFS installs its driver in the user's global config.
	gitIn(t, repo, "config", "--global", "filter.lfs.clean", "git-lfs clean -- %f")
	gitIn(t, repo, "config", "filter.planted.clean", "cat")
	g := newGitInfo(git.runner, nil, time.Now)

	args, ok := g.filtersOff(t.Context(), repo)

	require.True(t, ok)
	assert.Equal(t, []string{
		"-c", "filter.planted.clean=",
		"-c", "filter.planted.process=",
		"-c", "filter.planted.required=false",
	}, args)
}

func TestReadChangedFilesSkipsARepoWhoseFilterCannotBeTurnedOff(t *testing.T) {
	git := newRealGit(t)
	repo := newRepo(t)
	gitIn(t, repo, "config", "filter.a=b.clean", "cat")
	g := newGitInfo(git.runner, nil, time.Now)

	assert.False(t, g.readChangedFiles(t.Context(), repo).ok)
}

func TestRepoRootAndMainWorktreeAreAskedAgainAfterFiveMinutes(t *testing.T) {
	git := newRealGit(t)
	dir := tempBase(t)
	clock := &fakeClock{now: cacheStart}
	g := newGitInfo(git.runner, nil, clock.Now)
	require.Empty(t, g.repoRoot(t.Context(), dir))
	require.Empty(t, g.mainWorktree(t.Context(), dir))

	gitIn(t, dir, "init", "-q", "-b", "main")
	clock.Advance(rootTTL - time.Second)
	assert.Empty(t, g.repoRoot(t.Context(), dir), "still cached")

	clock.Advance(time.Second)
	assert.Equal(t, dir, g.repoRoot(t.Context(), dir))
	assert.Equal(t, dir, g.mainWorktree(t.Context(), dir))

	clock.Advance(rootTTL)
	g.dropExpired()
	g.mu.Lock()
	defer g.mu.Unlock()
	assert.Empty(t, g.roots, "folders no session asked about lately are forgotten")
	assert.Empty(t, g.mainWorktrees)
}

func TestRepoRootAsksTheNearestExistingDirectoryAndRemembersNoRepo(t *testing.T) {
	git := newRealGit(t)
	repo := newRepo(t)
	outside := tempBase(t)
	g := newGitInfo(git.runner, nil, time.Now)

	// A directory the session deleted: its nearest existing parent counts.
	assert.Equal(t, repo, g.repoRoot(t.Context(), filepath.Join(repo, "gone", "deeper")))
	assert.Empty(t, g.repoRoot(t.Context(), outside))
	calls := git.count()

	assert.Equal(t, repo, g.repoRoot(t.Context(), repo))
	assert.Empty(t, g.repoRoot(t.Context(), outside))
	assert.Equal(t, calls, git.count(), "both answers are cached")
}

func TestRepoRootAsksAgainAfterAFailureThatIsNotNoRepo(t *testing.T) {
	calls := 0
	failing := func(context.Context, string, ...string) ([]byte, error) {
		calls++
		return nil, context.DeadlineExceeded
	}
	g := newGitInfo(failing, nil, time.Now)
	dir := tempBase(t)

	assert.Empty(t, g.repoRoot(t.Context(), dir))
	assert.Empty(t, g.repoRoot(t.Context(), dir))
	assert.Equal(t, 2, calls)
}

func TestMainWorktreeOfALinkedWorktree(t *testing.T) {
	git := newRealGit(t)
	repo := newRepo(t)
	linked := filepath.Join(filepath.Dir(repo), "repo-topic")
	gitIn(t, repo, "worktree", "add", "-q", "-b", "topic", linked)
	g := newGitInfo(git.runner, nil, time.Now)

	assert.Equal(t, repo, g.mainWorktree(t.Context(), linked))
	assert.Equal(t, repo, g.mainWorktree(t.Context(), repo))
	assert.Equal(t, linked, g.repoRoot(t.Context(), linked))
	assert.Equal(t, "topic", g.branch(t.Context(), linked))
}

func TestBranchPRIsCachedLongerWhenFound(t *testing.T) {
	clock := &fakeClock{now: cacheStart}
	gh := &fakeBranchPRs{pr: func(_, branch string) *branchPR {
		if branch == "with-pr" {
			return &branchPR{url: "https://github.com/acme/a/pull/1", state: "OPEN", headOID: "abc"}
		}
		return nil
	}}
	g := newGitInfo(nil, gh.run, clock.Now)
	lookUp := func(branch string) *branchPR {
		pr, err := g.branchPR(t.Context(), "/repo", branch)
		require.NoError(t, err)
		return pr
	}

	assert.Equal(t, &branchPR{url: "https://github.com/acme/a/pull/1", state: "OPEN", headOID: "abc"}, lookUp("with-pr"))
	assert.Nil(t, lookUp("without"))
	clock.Advance(noBranchPRTTL)
	lookUp("with-pr")
	lookUp("without")
	clock.Advance(branchPRTTL - noBranchPRTTL)
	lookUp("with-pr")

	assert.Equal(t, []string{"/repo with-pr", "/repo without", "/repo without", "/repo with-pr"}, gh.callList())
}

// listedPRs is `gh pr list --json <fields>` over prs (newest first),
// with only the fields asked for, as gh prints them.
func listedPRs(prs ...map[string]any) Runner {
	return func(_ context.Context, _ string, args ...string) ([]byte, error) {
		fields := ""
		for i, a := range args {
			if a == "--json" && i+1 < len(args) {
				fields = args[i+1]
			}
		}
		limit := len(prs)
		for i, a := range args {
			if a == "--limit" && i+1 < len(args) {
				n, err := strconv.Atoi(args[i+1])
				if err != nil {
					return nil, err
				}
				limit = min(limit, n)
			}
		}
		out := []map[string]any{}
		for _, pr := range prs[:limit] {
			kept := map[string]any{}
			for f := range strings.SplitSeq(fields, ",") {
				if v, ok := pr[f]; ok {
					kept[f] = v
				}
			}
			out = append(out, kept)
		}
		return json.Marshal(out)
	}
}

func TestBranchPRSkipsAnotherForksPRWithTheSameBranchName(t *testing.T) {
	const (
		forkHead = "1111111111111111111111111111111111111111"
		ownHead  = "2222222222222222222222222222222222222222"
	)
	stranger := map[string]any{"url": "https://github.com/acme/a/pull/9", "state": "OPEN", "headRefOid": forkHead, "isCrossRepository": true}
	own := map[string]any{"url": "https://github.com/acme/a/pull/3", "state": "MERGED", "headRefOid": ownHead, "isCrossRepository": false}
	tests := []struct {
		name     string
		prs      []map[string]any
		contains []string
		want     *branchPR
	}{
		{
			name: "this repo's own older PR",
			prs:  []map[string]any{stranger, own},
			want: &branchPR{url: "https://github.com/acme/a/pull/3", state: "MERGED", headOID: ownHead},
		},
		{
			name: "only a stranger's fork PR",
			prs:  []map[string]any{stranger},
		},
		{
			name:     "a fork PR whose head is in the local branch",
			prs:      []map[string]any{stranger, own},
			contains: []string{forkHead + " fix-typo"},
			want:     &branchPR{url: "https://github.com/acme/a/pull/9", state: "OPEN", headOID: forkHead},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			git := &fakeGit{roots: []string{"/repo"}, contains: tt.contains}
			g := newGitInfo(git.run, listedPRs(tt.prs...), time.Now)

			pr, err := g.branchPR(t.Context(), "/repo", "fix-typo")

			require.NoError(t, err)
			assert.Equal(t, tt.want, pr)
		})
	}
}

func TestBranchPRWaitsTenMinutesAfterFindingGHLoggedOut(t *testing.T) {
	clock := &fakeClock{now: cacheStart}
	var mu sync.Mutex
	calls := 0
	loggedOut := func(context.Context, string, ...string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		return nil, exitCodeError{code: ghAuthRequired}
	}
	g := newGitInfo(nil, loggedOut, clock.Now)
	lookUp := func(branch string) {
		pr, err := g.branchPR(t.Context(), "/repo", branch)
		require.NoError(t, err)
		assert.Nil(t, pr)
	}

	lookUp("feature")
	clock.Advance(noBranchPRTTL)
	lookUp("feature")
	lookUp("other")
	mu.Lock()
	assert.Equal(t, 1, calls, "no gh call while it is known to be logged out")
	mu.Unlock()

	clock.Advance(10*time.Minute - noBranchPRTTL)
	lookUp("feature")
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 2, calls)
}

func TestBranchPRWithoutUsableGHIsNone(t *testing.T) {
	g := newGitInfo(nil, execRunner(""), time.Now)
	pr, err := g.branchPR(t.Context(), "/repo", "feature")
	require.NoError(t, err)
	assert.Nil(t, pr)
}
