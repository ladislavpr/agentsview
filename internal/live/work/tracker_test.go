package work

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeGitHub answers `gh pr list --head=` from branchPRs and
// `gh api graphql` from statuses (a PR's JSON by URL), counting the
// GraphQL calls.
type fakeGitHub struct {
	mu           sync.Mutex
	branchPRs    map[string]*branchPR
	statuses     map[string]string
	graphqlCalls [][]string
	listCalls    int
	unavailable  bool
	// rateLimit is the GraphQL answer's rateLimit object; 4000 points left
	// when empty.
	rateLimit string
}

func (f *fakeGitHub) run(_ context.Context, _ string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.unavailable {
		return nil, &exec.Error{Name: "gh", Err: exec.ErrNotFound}
	}
	if len(args) > 2 && args[0] == "pr" && args[1] == "list" {
		f.listCalls++
		branch := strings.TrimPrefix(args[2], "--head=")
		var found []map[string]string
		if pr := f.branchPRs[branch]; pr != nil {
			found = append(found, map[string]string{"url": pr.url, "state": pr.state, "headRefOid": pr.headOID})
		}
		return json.Marshal(found)
	}
	if len(args) > 1 && args[0] == "api" && args[1] == "graphql" {
		vars := map[string]string{}
		for i := 4; i+1 < len(args); i += 2 {
			k, v, _ := strings.Cut(args[i+1], "=")
			vars[k] = v
		}
		var urls []string
		limit := f.rateLimit
		if limit == "" {
			limit = `{"remaining":4000,"resetAt":"2026-12-01T11:00:00Z"}`
		}
		parts := []string{`"rateLimit":` + limit}
		for i := 0; ; i++ {
			owner, ok := vars[fmt.Sprintf("o%d", i)]
			if !ok {
				break
			}
			url := fmt.Sprintf("https://github.com/%s/%s/pull/%s", owner, vars[fmt.Sprintf("r%d", i)], vars[fmt.Sprintf("n%d", i)])
			urls = append(urls, url)
			if pr, ok := f.statuses[url]; ok {
				parts = append(parts, fmt.Sprintf(`"p%d":{"pullRequest":%s}`, i, pr))
			}
		}
		f.graphqlCalls = append(f.graphqlCalls, urls)
		return []byte(`{"data":{` + strings.Join(parts, ",") + `}}`), nil
	}
	return nil, fmt.Errorf("unexpected gh call: %s", strings.Join(args, " "))
}

func (f *fakeGitHub) graphql() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]string{}, f.graphqlCalls...)
}

func prJSON(state, mergeState, head string) string {
	return fmt.Sprintf(`{"state":%q,"isDraft":false,"mergeable":"MERGEABLE","mergeStateStatus":%q,"reviewDecision":null,"headRefOid":%q,"isInMergeQueue":false,"autoMergeRequest":null,"comments":{"totalCount":0},"reviewThreads":{"totalCount":0,"nodes":[]},"commits":{"nodes":[{"commit":{"statusCheckRollup":null}}]}}`, state, mergeState, head)
}

func headOf(t *testing.T, repo, ref string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "rev-parse", ref)
	cmd.Dir = repo
	out, err := cmd.Output()
	require.NoError(t, err)
	return strings.TrimSpace(string(out))
}

// transcriptLine is a JSONL line of the given blocks at a time.
func transcriptLine(t *testing.T, typ string, at time.Time, cwd string, blocks ...map[string]any) string {
	t.Helper()
	l := map[string]any{"type": typ, "timestamp": at.UTC().Format(time.RFC3339Nano), "message": map[string]any{"content": blocks}}
	if cwd != "" {
		l["cwd"] = cwd
	}
	out, err := json.Marshal(l)
	require.NoError(t, err)
	return string(out) + "\n"
}

type trackerFixture struct {
	repo, transcript string
	git              *realGit
	gh               *fakeGitHub
	clock            *fakeClock
	tracker          *Tracker
}

// newTrackerFixture is a session in a repo on branch feature (two commits
// past main), whose transcript shows an edit of x.ts and a PR it opened.
func newTrackerFixture(t *testing.T) *trackerFixture {
	t.Helper()
	git := newRealGit(t)
	repo := newRepo(t)
	f := &trackerFixture{
		repo:       repo,
		transcript: filepath.Join(tempBase(t), "session.jsonl"),
		git:        git,
		gh:         &fakeGitHub{branchPRs: map[string]*branchPR{}, statuses: map[string]string{}},
		clock:      &fakeClock{now: time.Now()},
	}
	require.NoError(t, os.WriteFile(filepath.Join(repo, "x.ts"), []byte("edited"), 0o600))
	editAt := time.Now().Add(time.Second)
	writeFile(t, f.transcript,
		transcriptLine(t, "assistant", editAt, repo, map[string]any{"type": "tool_use", "id": "e1", "name": "Edit", "input": map[string]any{"file_path": filepath.Join(repo, "x.ts")}})+
			transcriptLine(t, "user", editAt, "", map[string]any{"type": "tool_result", "tool_use_id": "e1", "content": "ok"})+
			transcriptLine(t, "assistant", editAt, repo, map[string]any{"type": "tool_use", "id": "b1", "name": "Bash", "input": map[string]any{"command": "gh pr create --fill"}})+
			transcriptLine(t, "user", editAt, "", map[string]any{"type": "tool_result", "tool_use_id": "b1", "content": "https://github.com/acme/repo/pull/5\n"}))
	f.tracker = NewTracker(Config{Git: git.runner, GH: f.gh.run, Home: testHome, Now: f.clock.Now})
	return f
}

func (f *trackerFixture) session() Session {
	return Session{ID: "s1", Cwd: f.repo, Branch: "recorded", TranscriptPath: f.transcript}
}

func (f *trackerFixture) work(t *testing.T, sessions ...Session) []SessionWork {
	t.Helper()
	got, err := f.tracker.Work(t.Context(), sessions)
	require.NoError(t, err)
	require.Len(t, got, len(sessions))
	return got
}

func TestTrackerWorkPutsTheSessionsWorkTogether(t *testing.T) {
	f := newTrackerFixture(t)
	head := headOf(t, f.repo, "feature")
	f.gh.branchPRs["feature"] = &branchPR{url: "https://github.com/acme/repo/pull/4", state: "OPEN", headOID: head}
	f.gh.statuses["https://github.com/acme/repo/pull/4"] = prJSON("OPEN", "CLEAN", head)
	f.gh.statuses["https://github.com/acme/repo/pull/5"] = prJSON("OPEN", "BEHIND", "abc1234")

	got := f.work(t, f.session())[0]

	pr4 := toPRStatus("https://github.com/acme/repo/pull/4", mustPR(t, prJSON("OPEN", "CLEAN", head)))
	pr5 := toPRStatus("https://github.com/acme/repo/pull/5", mustPR(t, prJSON("OPEN", "BEHIND", "abc1234")))
	assert.Equal(t, SessionWork{
		Root:    f.repo,
		Branch:  "feature",
		Repos:   []RepoRef{},
		Changes: []RepoChanges{{Path: f.repo, Name: "repo", Branch: "feature", OwnFiles: []string{"x.ts"}, OtherFiles: 0, OtherPaths: []string{}}},
		PRs: []SessionPR{
			{URL: "https://github.com/acme/repo/pull/4", Label: "repo#4", Status: &pr4, ReadyToMerge: true, Fixes: []FixItem{}},
			{URL: "https://github.com/acme/repo/pull/5", Label: "repo#5", Status: &pr5, Fixes: []FixItem{{Kind: FixBehind}}},
		},
		Unpushed: []RepoRef{},
	}, got)
}

func mustPR(t *testing.T, raw string) gqlPR {
	t.Helper()
	var pr gqlPR
	require.NoError(t, json.Unmarshal([]byte(raw), &pr))
	return pr
}

func TestTrackerWorkFlagsABranchWithoutAPR(t *testing.T) {
	f := newTrackerFixture(t)
	// The remote's main is the local main: feature has two commits it lacks.
	gitIn(t, f.repo, "update-ref", "refs/remotes/origin/main", headOf(t, f.repo, "main"))

	got := f.work(t, f.session())[0]

	assert.Equal(t, []RepoRef{{Path: f.repo, Name: "repo", Branch: "feature"}}, got.Unpushed)
}

func TestTrackerWorkWithoutGHHasPRsWithoutStatus(t *testing.T) {
	f := newTrackerFixture(t)
	f.gh.unavailable = true

	got := f.work(t, f.session())[0]

	assert.Equal(t, []SessionPR{{URL: "https://github.com/acme/repo/pull/5", Label: "repo#5", Fixes: []FixItem{}}}, got.PRs)
}

func TestTrackerWorkOutsideARepoUsesTheRecordedBranch(t *testing.T) {
	f := newTrackerFixture(t)
	s := Session{ID: "s2", Cwd: tempBase(t), Branch: "recorded"}

	got := f.work(t, s)[0]

	assert.Equal(t, SessionWork{Branch: "recorded", Repos: []RepoRef{}, Changes: []RepoChanges{}, PRs: []SessionPR{}, Unpushed: []RepoRef{}}, got)
}

func TestTrackerWorkReadsAllSessionsPRsInOneQuery(t *testing.T) {
	f := newTrackerFixture(t)
	other := filepath.Join(filepath.Dir(f.transcript), "other.jsonl")
	writeFile(t, other, transcriptLine(t, "assistant", time.Now(), f.repo,
		map[string]any{"type": "tool_use", "id": "b2", "name": "Bash", "input": map[string]any{"command": "gh pr create"}})+
		transcriptLine(t, "user", time.Now(), "", map[string]any{"type": "tool_result", "tool_use_id": "b2", "content": "https://github.com/acme/other/pull/9"}))

	f.work(t, f.session(), Session{ID: "s2", Cwd: f.repo, TranscriptPath: other})

	require.Len(t, f.gh.graphql(), 1)
	assert.ElementsMatch(t, []string{"https://github.com/acme/repo/pull/5", "https://github.com/acme/other/pull/9"}, f.gh.graphql()[0])
}

func TestTrackerComputesASessionAgainOnlyWhenDue(t *testing.T) {
	f := newTrackerFixture(t)
	f.work(t, f.session())
	calls := f.git.count()

	f.clock.Advance(refreshInterval - time.Second)
	f.work(t, f.session())
	assert.Equal(t, calls, f.git.count(), "unchanged transcript, not yet due")

	// The transcript grew: computed again (git answers still cached are
	// reused, so count only that the new edit shows).
	require.NoError(t, os.WriteFile(filepath.Join(f.repo, "y.ts"), []byte("new"), 0o600))
	editAt := f.clock.Now().Add(time.Hour)
	appendFile(t, f.transcript, []byte(
		transcriptLine(t, "assistant", editAt, f.repo, map[string]any{"type": "tool_use", "id": "e2", "name": "Write", "input": map[string]any{"file_path": filepath.Join(f.repo, "y.ts")}})+
			transcriptLine(t, "user", editAt, "", map[string]any{"type": "tool_result", "tool_use_id": "e2", "content": "ok"})))
	f.clock.Advance(shortTTL)
	got := f.work(t, f.session())[0]
	require.Len(t, got.Changes, 1)
	assert.Equal(t, []string{"y.ts", "x.ts"}, got.Changes[0].OwnFiles)

	calls = f.git.count()
	f.clock.Advance(refreshInterval)
	f.work(t, f.session())
	assert.Greater(t, f.git.count(), calls, "due after the refresh interval")
}

func TestTrackerLooksUpNoBranchPRWhileTheHourlyBudgetRunsLow(t *testing.T) {
	f := newTrackerFixture(t)
	head := headOf(t, f.repo, "feature")
	f.gh.branchPRs["feature"] = &branchPR{url: "https://github.com/acme/repo/pull/4", state: "OPEN", headOID: head}
	resetAt := f.clock.Now().Add(30 * time.Minute)
	f.gh.rateLimit = fmt.Sprintf(`{"remaining":%d,"resetAt":%q}`, rateReserve-1, resetAt.UTC().Format(time.RFC3339))
	f.work(t, f.session())
	require.Equal(t, 1, f.gh.listCalls)

	// Past the branch's cache time, and pruned: still no gh call, and the
	// PR found last still shows.
	f.clock.Advance(branchPRTTL + refreshInterval)
	f.tracker.Prune([]Session{f.session()})
	got := f.work(t, f.session())[0]
	assert.Equal(t, 1, f.gh.listCalls)
	require.Len(t, got.PRs, 2)
	assert.Equal(t, "https://github.com/acme/repo/pull/4", got.PRs[0].URL)

	f.clock.Advance(resetAt.Sub(f.clock.Now()))
	f.work(t, f.session())
	assert.Equal(t, 2, f.gh.listCalls, "looked up again once the budget refilled")
}

func TestTrackerPruneForgetsEndedSessions(t *testing.T) {
	f := newTrackerFixture(t)
	f.work(t, f.session())

	f.tracker.Prune(nil)

	f.tracker.mu.Lock()
	assert.Empty(t, f.tracker.results)
	f.tracker.mu.Unlock()
	f.tracker.transcripts.mu.Lock()
	assert.Empty(t, f.tracker.transcripts.files)
	f.tracker.transcripts.mu.Unlock()
}

func TestTrackerWorkFailsOnlyWhenCanceled(t *testing.T) {
	f := newTrackerFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := f.tracker.Work(ctx, []Session{f.session()})
	assert.ErrorIs(t, err, context.Canceled)
}

// blockingGit holds every git call until release closes, counting the
// calls running at once.
type blockingGit struct {
	mu            sync.Mutex
	running, most int
	release       chan struct{}
}

func (b *blockingGit) run(ctx context.Context, _ string, _ ...string) ([]byte, error) {
	b.mu.Lock()
	b.running++
	b.most = max(b.most, b.running)
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		b.running--
		b.mu.Unlock()
	}()
	select {
	case <-b.release:
	case <-ctx.Done():
	}
	return nil, exitCodeError{code: gitNotARepo}
}

func TestTrackerRunsAtMostFourGitProcessesAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		git := &blockingGit{release: make(chan struct{})}
		tracker := NewTracker(Config{Git: git.run, GH: (&fakeGitHub{}).run, Home: testHome})
		base := tempBase(t)
		var sessions []Session
		for i := range 10 {
			dir := filepath.Join(base, fmt.Sprintf("s%d", i))
			require.NoError(t, os.Mkdir(dir, 0o755))
			sessions = append(sessions, Session{ID: fmt.Sprintf("s%d", i), Cwd: dir})
		}

		done := make(chan error, 1)
		go func() {
			_, err := tracker.Work(t.Context(), sessions)
			done <- err
		}()
		synctest.Wait()
		git.mu.Lock()
		assert.Equal(t, 4, git.running, "ten sessions, four git processes")
		git.mu.Unlock()

		close(git.release)
		require.NoError(t, <-done)
		git.mu.Lock()
		defer git.mu.Unlock()
		assert.Equal(t, 4, git.most)
	})
}
