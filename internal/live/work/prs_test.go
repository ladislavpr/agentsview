package work

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// prsFixture is a set of repos under a temporary base: base/repos/<name>
// and the session's own directory base/work/started-here.
type prsFixture struct {
	base, cwd string
	git       *fakeGit
	gh        *fakeBranchPRs
	tracker   *Tracker
}

func newPRsFixture(t *testing.T, repos ...string) *prsFixture {
	t.Helper()
	base := tempBase(t)
	f := &prsFixture{base: base, cwd: mkdirs(t, base, "work/started-here")[0]}
	f.git = &fakeGit{roots: []string{f.cwd}, branches: map[string]string{}, counts: map[string]int{}}
	for _, name := range repos {
		mkdirs(t, base, "repos/"+name+"/src")
		f.git.roots = append(f.git.roots, f.repo(name))
	}
	f.gh = &fakeBranchPRs{pr: func(dir, branch string) *branchPR {
		return &branchPR{url: f.prURL(dir, branch), state: "OPEN", headOID: "pr-head"}
	}}
	f.tracker = NewTracker(Config{Git: f.git.run, GH: f.gh.run, Home: testHome})
	return f
}

func (f *prsFixture) repo(name string) string { return filepath.Join(f.base, "repos", name) }

func (f *prsFixture) prURL(dir, branch string) string {
	return fmt.Sprintf("https://github.com/acme/%s/pull/%s", filepath.Base(dir), branch)
}

func (f *prsFixture) ref(name, branch string) RepoRef {
	return RepoRef{Path: f.repo(name), Name: name, Branch: branch}
}

func (f *prsFixture) resolve(t *testing.T, w *transcriptWork, cwdBranch string) sessionPRs {
	t.Helper()
	root := f.tracker.git.repoRoot(t.Context(), f.cwd)
	got, err := f.tracker.resolvePRs(t.Context(), w, f.cwd, root, cwdBranch)
	require.NoError(t, err)
	return got
}

func dirsWork(dirs ...workDir) *transcriptWork { return &transcriptWork{dirs: dirs} }

func TestResolvePRsListsWorkedOnBranchesFirstThenCreatedPRs(t *testing.T) {
	f := newPRsFixture(t, "a", "b")
	f.git.branches[f.repo("b")] = "main"
	w := dirsWork(workDir{dir: filepath.Join(f.repo("a"), "src")}, workDir{dir: f.repo("b")})
	w.createdPRs = []string{"https://github.com/acme/c/pull/5"}

	got := f.resolve(t, w, "own-branch")

	assert.Equal(t, []string{"https://github.com/acme/a/pull/now-branch", "https://github.com/acme/c/pull/5"}, got.prURLs)
	assert.Equal(t, []RepoRef{f.ref("a", "now-branch"), f.ref("b", "main")}, got.otherRepos)
	assert.Equal(t, []string{f.repo("a") + " now-branch"}, f.gh.callList(), "a base branch is never looked up")
}

func TestResolvePRsUsesTheBranchACommitOrPushReported(t *testing.T) {
	f := newPRsFixture(t, "a")

	got := f.resolve(t, dirsWork(workDir{dir: f.repo("a"), branch: "pushed-x"}), "")

	assert.Equal(t, []RepoRef{f.ref("a", "pushed-x")}, got.otherRepos)
	assert.Equal(t, []string{"https://github.com/acme/a/pull/pushed-x"}, got.prURLs)
	assert.Empty(t, f.git.called("rev-parse --abbrev-ref"))
}

func TestResolvePRsReplacesAReportedBranchUnsafeToShow(t *testing.T) {
	f := newPRsFixture(t, "a")

	// A right-to-left override would show the name reversed.
	got := f.resolve(t, dirsWork(workDir{dir: f.repo("a"), branch: "fix-\u202egnp.exe"}), "")

	assert.Equal(t, []RepoRef{f.ref("a", "now-branch")}, got.otherRepos)
}

func TestResolvePRsTakesEachReposNewestWork(t *testing.T) {
	f := newPRsFixture(t, "a")

	// A later edit there means the branch checked out now.
	got := f.resolve(t, dirsWork(workDir{dir: filepath.Join(f.repo("a"), "src")}, workDir{dir: f.repo("a"), branch: "old-branch"}), "")

	assert.Equal(t, []RepoRef{f.ref("a", "now-branch")}, got.otherRepos)
}

func TestResolvePRsKeepsTheOwnRepoOutOfOtherRepos(t *testing.T) {
	f := newPRsFixture(t)

	got := f.resolve(t, dirsWork(workDir{dir: filepath.Join(f.cwd, "src")}), "own-branch")

	assert.Empty(t, got.otherRepos)
	assert.Equal(t, []string{f.cwd + " own-branch"}, f.gh.callList())
}

func TestResolvePRsFallsBackToTheOwnBranchWhenNothingChanged(t *testing.T) {
	f := newPRsFixture(t)
	notARepo := mkdirs(t, f.base, "not-a-repo/x")[0]

	f.resolve(t, dirsWork(), "own-branch")
	f.tracker = NewTracker(Config{Git: f.git.run, GH: f.gh.run})
	f.resolve(t, dirsWork(workDir{dir: notARepo}), "own-branch")
	f.resolve(t, nil, "main")

	assert.Equal(t, []string{f.cwd + " own-branch", f.cwd + " own-branch"}, f.gh.callList())
}

func TestResolvePRsKeepsAtMostFourRepos(t *testing.T) {
	f := newPRsFixture(t, "r1", "r2", "r3", "r4", "r5")
	var dirs []workDir
	for _, name := range []string{"r1", "r2", "r3", "r4", "r5"} {
		dirs = append(dirs, workDir{dir: f.repo(name)})
	}

	got := f.resolve(t, dirsWork(dirs...), "")

	names := []string{}
	for _, r := range got.otherRepos {
		names = append(names, r.Name)
	}
	assert.Equal(t, []string{"r1", "r2", "r3", "r4"}, names)
	assert.Len(t, got.prURLs, 4)
}

func TestResolvePRsKeepsUpToTwelveCreatedPRs(t *testing.T) {
	f := newPRsFixture(t)
	var created []string
	for i := range 15 {
		created = append(created, fmt.Sprintf("https://github.com/acme/c/pull/%d", i+1))
	}

	got := f.resolve(t, &transcriptWork{createdPRs: created}, "")

	assert.Equal(t, created[:12], got.prURLs)
}

func TestResolvePRsSkipsBranchNamesACommandLineCouldMisread(t *testing.T) {
	f := newPRsFixture(t, "a")

	// A reported branch (before workRepos) and the recorded or checked-out
	// one (the fallback lookup) go through the same check.
	for _, branch := range []string{"--upload-pack=x", "two words"} {
		f.resolve(t, dirsWork(workDir{dir: f.repo("a"), branch: branch}), "")
	}
	for _, branch := range []string{"--upload-pack=x", "two words", "esc\x1bape", "fix-\u202egnp", "line\u2028break", "bad-\xff-utf8"} {
		f.resolve(t, nil, branch)
	}

	assert.Empty(t, f.gh.callList())
}

// unpushed resolves a session whose only work is a commit on branch in
// repos/<branch>, with fresh caches.
func unpushedFor(t *testing.T, branch string, pr func(dir, branch string) *branchPR, counts map[string]int) ([]RepoRef, *fakeGit) {
	t.Helper()
	f := newPRsFixture(t, branch)
	f.gh.pr = pr
	f.git.counts = counts
	return f.resolve(t, dirsWork(workDir{dir: f.repo(branch), branch: branch}), "").unpushed, f.git
}

func noPR(string, string) *branchPR { return nil }

func prWithState(state string) func(dir, branch string) *branchPR {
	return func(dir, branch string) *branchPR {
		return &branchPR{url: "https://github.com/acme/" + filepath.Base(dir) + "/pull/1", state: state, headOID: "pr-head"}
	}
}

func TestUnpushedFlagsABranchWithoutAPRAheadOfTheBase(t *testing.T) {
	got, _ := unpushedFor(t, "no-pr", noPR, map[string]int{"origin/HEAD": 2})
	require.Len(t, got, 1)
	assert.Equal(t, "no-pr", got[0].Name)
	assert.Equal(t, "no-pr", got[0].Branch)

	got, _ = unpushedFor(t, "no-pr-yet", noPR, map[string]int{"origin/HEAD": 0})
	assert.Empty(t, got)
}

func TestUnpushedComparesToOriginMainOrMasterWithoutARemoteDefault(t *testing.T) {
	got, git := unpushedFor(t, "old-remote", noPR, map[string]int{"origin/master": 1})

	assert.Len(t, got, 1)
	ranges := []string{}
	for _, c := range git.called("rev-list --count ") {
		_, r, _ := strings.Cut(c, "--count ")
		ranges = append(ranges, r)
	}
	assert.Equal(t, []string{"origin/HEAD..old-remote", "origin/main..old-remote", "origin/master..old-remote"}, ranges)
}

func TestUnpushedFlagsCommitsNotPushedToAnOpenPR(t *testing.T) {
	got, _ := unpushedFor(t, "ahead-of-pr", prWithState("OPEN"), map[string]int{"pr-head": 1})
	assert.Len(t, got, 1)

	got, _ = unpushedFor(t, "in-pr", prWithState("OPEN"), map[string]int{"pr-head": 0})
	assert.Empty(t, got)
}

func TestUnpushedFlagsCommitsAfterAMergedPROnly(t *testing.T) {
	got, _ := unpushedFor(t, "merged", prWithState("MERGED"), map[string]int{"pr-head": 0, "origin/HEAD": 5})
	assert.Empty(t, got)

	got, _ = unpushedFor(t, "merged-then-more", prWithState("MERGED"), map[string]int{"pr-head": 3, "origin/HEAD": 5})
	assert.Len(t, got, 1)
}

func TestUnpushedNeverFlagsABaseBranchOrAnUncomparableOne(t *testing.T) {
	got, _ := unpushedFor(t, "main", noPR, map[string]int{"origin/HEAD": 4})
	assert.Empty(t, got)

	got, _ = unpushedFor(t, "unknown-refs", noPR, map[string]int{})
	assert.Empty(t, got)
}
