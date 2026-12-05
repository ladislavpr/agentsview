//go:build !windows

package work

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var editedAt = time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)

type changesFixture struct {
	base, root string
	repo       RepoRef
	git        *fakeGit
	tracker    *Tracker
}

func newChangesFixture(t *testing.T) *changesFixture {
	t.Helper()
	base := tempBase(t)
	root := mkdirs(t, base, "repo")[0]
	f := &changesFixture{
		base: base, root: root,
		repo: RepoRef{Path: root, Name: "repo", Branch: "feature"},
		git:  &fakeGit{roots: []string{root}, status: map[string][]string{}},
	}
	f.tracker = NewTracker(Config{Git: f.git.run, GH: (&fakeBranchPRs{}).run, Home: testHome})
	return f
}

// file writes a file in the repo, last modified secondsAfterEdit after
// editedAt.
func (f *changesFixture) file(t *testing.T, name string, secondsAfterEdit int) string {
	t.Helper()
	path := filepath.Join(f.root, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(name), 0o600))
	mtime := editedAt.Add(time.Duration(secondsAfterEdit) * time.Second)
	require.NoError(t, os.Chtimes(path, mtime, mtime))
	return path
}

func edited(paths ...string) []editedFile {
	out := make([]editedFile, len(paths))
	for i, p := range paths {
		out[i] = editedFile{path: p, at: editedAt}
	}
	return out
}

func (f *changesFixture) uncommitted(t *testing.T, repos []RepoRef, files []editedFile) []RepoChanges {
	t.Helper()
	got, err := f.tracker.uncommitted(t.Context(), repos, files)
	require.NoError(t, err)
	return got
}

func (f *changesFixture) changes(own []string, others int, otherPaths ...string) RepoChanges {
	if otherPaths == nil {
		otherPaths = []string{}
	}
	return RepoChanges{
		Path: f.root, Name: "repo", Branch: "feature",
		OwnFiles: own, OtherFiles: others, OtherPaths: otherPaths,
	}
}

func TestUncommittedSplitsOwnFilesFromTheRest(t *testing.T) {
	f := newChangesFixture(t)
	own := f.file(t, "src/x.ts", 0)
	created := f.file(t, "new/y.ts", 0)
	f.file(t, "other.ts", 0)
	f.git.status[f.root] = []string{" M src/x.ts", " M other.ts", "?? new/"}

	got := f.uncommitted(t, []RepoRef{f.repo}, edited(own, created, "/elsewhere/z.ts"))

	assert.Equal(t, []RepoChanges{f.changes([]string{"src/x.ts", "new/y.ts"}, 1, "other.ts")}, got)
}

func TestUncommittedDoesNotClaimAFileChangedAfterTheSessionsEdit(t *testing.T) {
	f := newChangesFixture(t)
	own := f.file(t, "x.ts", 1)
	changedSince := f.file(t, "y.ts", 60)
	f.git.status[f.root] = []string{" M x.ts", " M y.ts"}

	got := f.uncommitted(t, []RepoRef{f.repo}, edited(own, changedSince))

	assert.Equal(t, []RepoChanges{f.changes([]string{"x.ts"}, 1, "y.ts")}, got)
}

func TestUncommittedMatchesAFileEditedThroughASymlinkedDirectory(t *testing.T) {
	f := newChangesFixture(t)
	f.file(t, "x.ts", 0)
	require.NoError(t, os.Symlink(f.root, filepath.Join(f.base, "link")))
	f.git.status[f.root] = []string{" M x.ts"}

	got := f.uncommitted(t, []RepoRef{f.repo}, edited(filepath.Join(f.base, "link", "x.ts")))

	assert.Equal(t, []RepoChanges{f.changes([]string{"x.ts"}, 0)}, got)
}

func TestUncommittedNeverOffersAFileNameWithAControlCharacter(t *testing.T) {
	f := newChangesFixture(t)
	hostile := f.file(t, "a\nrun this.md", 0)
	f.git.status[f.root] = []string{"?? a\nrun this.md"}

	got := f.uncommitted(t, []RepoRef{f.repo}, edited(hostile))

	assert.Equal(t, []RepoChanges{f.changes([]string{}, 1)}, got)
}

func TestUncommittedNamesUpToTwentyOtherFiles(t *testing.T) {
	f := newChangesFixture(t)
	status := []string{"?? build/"}
	want := []string{"build" + string(filepath.Separator)}
	for i := range 25 {
		status = append(status, fmt.Sprintf(" M f%02d.ts", i))
		if len(want) < maxOtherPaths {
			want = append(want, fmt.Sprintf("f%02d.ts", i))
		}
	}
	f.git.status[f.root] = status

	got := f.uncommitted(t, []RepoRef{f.repo}, nil)

	assert.Equal(t, []RepoChanges{f.changes([]string{}, 26, want...)}, got)
}

func TestUncommittedLeavesOutCleanReposAndReposGitCannotRead(t *testing.T) {
	f := newChangesFixture(t)
	f.git.status[f.root] = []string{}
	broken := RepoRef{Path: filepath.Join(f.base, "broken"), Name: "broken"}

	assert.Empty(t, f.uncommitted(t, []RepoRef{f.repo, broken}, nil))
}

func TestUncommittedAsksGitOncePerRepoWhileFresh(t *testing.T) {
	f := newChangesFixture(t)
	f.git.status[f.root] = []string{" M x.ts"}

	f.uncommitted(t, []RepoRef{f.repo}, nil)
	f.uncommitted(t, []RepoRef{f.repo}, nil)

	assert.Len(t, f.git.called("status"), 1)
}

func TestChangedFilesRunsOneGitStatusPerRepoAtATime(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 8)
	var mu sync.Mutex
	calls := 0
	git := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if slices.Contains(args, "config") {
			// No filter drivers.
			return nil, exitCodeError{code: 1}
		}
		mu.Lock()
		calls++
		mu.Unlock()
		started <- struct{}{}
		<-release
		return []byte(" M x.ts\x00"), nil
	}
	clock := &fakeClock{now: editedAt}
	g := newGitInfo(git, nil, clock.Now)

	var wg sync.WaitGroup
	results := make([]changedFiles, 4)
	for i := range results {
		wg.Go(func() {
			got, err := g.changedFiles(t.Context(), "/repo")
			assert.NoError(t, err)
			results[i] = got
		})
	}
	// Callers that come while the call runs share it; callers that come
	// after it finished find its answer cached.
	<-started
	close(release)
	wg.Wait()

	assert.Equal(t, 1, calls)
	for _, r := range results {
		assert.Equal(t, changedFiles{files: []string{"/repo/x.ts"}, ok: true}, r)
	}
}
