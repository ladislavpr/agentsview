package work

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const prA = "https://github.com/acme/a/pull/7"

// exitCodeError is a failed command's error with its exit status.
type exitCodeError struct{ code int }

func (e exitCodeError) Error() string { return fmt.Sprintf("exit status %d", e.code) }
func (e exitCodeError) ExitCode() int { return e.code }

func TestParsePRURLAcceptsOnlyAWholePRURL(t *testing.T) {
	ref, ok := parsePRURL(prA)
	require.True(t, ok)
	assert.Equal(t, prRef{owner: "acme", repo: "a", number: 7}, ref)
	for _, url := range []string{prA + "/files", "--repo=x " + prA, `https://github.com/a"b/c/pull/1`, "https://gitlab.com/a/b/pull/1"} {
		_, ok := parsePRURL(url)
		assert.False(t, ok, url)
	}
	assert.Equal(t, "a#7", prLabel(prA))
}

func TestPRQueryArgsPassValuesAsVariables(t *testing.T) {
	args := prQueryArgs([]prRef{{owner: "acme", repo: "a", number: 7}, {owner: "other", repo: "b", number: 8}})
	require.Len(t, args, 16)
	query := args[3]

	assert.Equal(t, []string{"api", "graphql", "-f"}, args[:3])
	assert.True(t, strings.HasPrefix(query, "query=query($o0: String!, $r0: String!, $n0: Int!, $o1: String!, $r1: String!, $n1: Int!) {\n"))
	assert.Contains(t, query, "p1: repository(owner: $o1, name: $r1) { pullRequest(number: $n1) { ...Pr } }")
	assert.Contains(t, query, "rateLimit { remaining resetAt }")
	assert.Contains(t, query, "fragment Pr on PullRequest {")
	assert.NotContains(t, query, "acme")
	assert.Equal(t, []string{"-f", "o0=acme", "-f", "r0=a", "-F", "n0=7", "-f", "o1=other", "-f", "r1=b", "-F", "n1=8"}, args[4:])
}

func basePR() gqlPR {
	var pr gqlPR
	pr.State, pr.Mergeable, pr.MergeStateStatus = "OPEN", "MERGEABLE", "CLEAN"
	pr.ReviewDecision, pr.HeadRefOID = new("APPROVED"), "abc"
	pr.Comments.TotalCount = 3
	pr.AutoMergeRequest = []byte("null")
	return pr
}

func withChecks(pr gqlPR, total int, checks ...gqlCheck) gqlPR {
	pr.Commits.Nodes = make([]struct {
		Commit struct {
			StatusCheckRollup *struct {
				Contexts struct {
					TotalCount int        `json:"totalCount"`
					Nodes      []gqlCheck `json:"nodes"`
				} `json:"contexts"`
			} `json:"statusCheckRollup"`
		} `json:"commit"`
	}, 1)
	rollup := &struct {
		Contexts struct {
			TotalCount int        `json:"totalCount"`
			Nodes      []gqlCheck `json:"nodes"`
		} `json:"contexts"`
	}{}
	rollup.Contexts.TotalCount, rollup.Contexts.Nodes = total, checks
	pr.Commits.Nodes[0].Commit.StatusCheckRollup = rollup
	return pr
}

func TestToPRStatusCountsChecks(t *testing.T) {
	s := toPRStatus(prA, withChecks(basePR(), 6,
		gqlCheck{Status: "COMPLETED", Conclusion: new("SUCCESS")},
		gqlCheck{Status: "COMPLETED", Conclusion: new("SKIPPED")},
		gqlCheck{Status: "COMPLETED", Conclusion: new("NEUTRAL")},
		gqlCheck{State: "SUCCESS"},
		gqlCheck{Status: "IN_PROGRESS"},
		gqlCheck{State: "PENDING"},
	))
	assert.Equal(t, "pending", s.Checks)
	assert.Equal(t, &ChecksDetail{Total: 6, Passing: 4, Failing: 0, Pending: 2}, s.ChecksDetail)
}

func TestToPRStatusFailsOnAnyFailingCheckOrStatus(t *testing.T) {
	for _, failed := range []gqlCheck{{Conclusion: new("TIMED_OUT")}, {Conclusion: new("STARTUP_FAILURE")}, {State: "ERROR"}} {
		s := toPRStatus(prA, withChecks(basePR(), 2, gqlCheck{Conclusion: new("SUCCESS")}, failed))
		assert.Equal(t, "failing", s.Checks)
	}
}

// rollupPR is an open PR whose head commit's rollup lists nodes, as
// GitHub's GraphQL API answers.
func rollupPR(t *testing.T, total int, nodes string) gqlPR {
	t.Helper()
	return mustPR(t, fmt.Sprintf(`{"state":"OPEN","mergeable":"MERGEABLE","mergeStateStatus":"CLEAN",`+
		`"commits":{"nodes":[{"commit":{"statusCheckRollup":{"contexts":{"totalCount":%d,"nodes":[%s]}}}}]}}`, total, nodes))
}

func TestToPRStatusCountsOnlyTheLatestRunOfEachCheck(t *testing.T) {
	run := func(workflow, name, conclusion, startedAt string) string {
		started, concl := "null", "null"
		if startedAt != "" {
			started = `"` + startedAt + `"`
		}
		status := "QUEUED"
		if conclusion != "" {
			concl, status = `"`+conclusion+`"`, "COMPLETED"
		}
		return fmt.Sprintf(`{"name":%q,"status":%q,"conclusion":%s,"startedAt":%s,`+
			`"checkSuite":{"workflowRun":{"workflow":{"name":%q}}}}`, name, status, concl, started, workflow)
	}
	tests := []struct {
		name   string
		nodes  []string
		checks string
		detail ChecksDetail
	}{
		{
			name: "a failed run passed on a re-run",
			nodes: []string{
				run("ci", "test", "SUCCESS", "2026-12-01T10:05:00Z"),
				run("ci", "test", "FAILURE", "2026-12-01T10:00:00Z"),
			},
			checks: "passing",
			detail: ChecksDetail{Total: 1, Passing: 1},
		},
		{
			name: "a passed run failed on a re-run",
			nodes: []string{
				run("ci", "test", "SUCCESS", "2026-12-01T10:00:00Z"),
				run("ci", "test", "FAILURE", "2026-12-01T10:05:00Z"),
			},
			checks: "failing",
			detail: ChecksDetail{Total: 1, Failing: 1},
		},
		{
			name: "a re-run still queued",
			nodes: []string{
				run("ci", "test", "FAILURE", "2026-12-01T10:00:00Z"),
				run("ci", "test", "", ""),
			},
			checks: "pending",
			detail: ChecksDetail{Total: 1, Pending: 1},
		},
		{
			name: "same name in two workflows",
			nodes: []string{
				run("ci", "test", "SUCCESS", "2026-12-01T10:00:00Z"),
				run("nightly", "test", "FAILURE", "2026-12-01T10:00:00Z"),
			},
			checks: "failing",
			detail: ChecksDetail{Total: 2, Passing: 1, Failing: 1},
		},
		{
			name:   "a run GitHub marked stale",
			nodes:  []string{run("ci", "test", "STALE", "2026-12-01T10:00:00Z"), `{"state":"SUCCESS"}`},
			checks: "passing",
			detail: ChecksDetail{Total: 2, Passing: 2},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := toPRStatus(prA, rollupPR(t, len(tt.nodes), strings.Join(tt.nodes, ",")))
			assert.Equal(t, tt.checks, s.Checks)
			assert.Equal(t, &tt.detail, s.ChecksDetail)
		})
	}
}

func TestToPRStatusWithoutARollupHasNoChecks(t *testing.T) {
	s := toPRStatus(prA, basePR())
	assert.Equal(t, "none", s.Checks)
	assert.Nil(t, s.ChecksDetail)
}

func TestToPRStatusCountsUnreadChecksAndThreadsPessimistically(t *testing.T) {
	pr := withChecks(basePR(), 120, gqlCheck{Conclusion: new("SUCCESS")})
	pr.ReviewThreads.TotalCount = 103
	pr.ReviewThreads.Nodes = []struct {
		IsResolved bool `json:"isResolved"`
	}{{IsResolved: true}, {IsResolved: false}}

	s := toPRStatus(prA, pr)
	assert.Equal(t, &ChecksDetail{Total: 120, Passing: 1, Failing: 0, Pending: 119}, s.ChecksDetail)
	assert.Equal(t, 102, s.UnresolvedThreads)
}

func TestToPRStatusMapsMergeStateAutoMergeAndQueue(t *testing.T) {
	pr := basePR()
	pr.IsInMergeQueue = true
	pr.AutoMergeRequest = []byte(`{"enabledAt":"2026-12-01T00:00:00Z"}`)
	assert.Equal(t, PRStatus{
		URL: prA, State: "OPEN", Checks: "none", ReviewDecision: "APPROVED",
		Mergeable: "MERGEABLE", MergeStateStatus: "CLEAN", CommentCount: 3,
		HeadOID: "abc", AutoMerge: true, InMergeQueue: true,
	}, toPRStatus(prA, pr))

	pr = basePR()
	pr.Mergeable, pr.MergeStateStatus, pr.ReviewDecision, pr.IsDraft = "", "", nil, true
	s := toPRStatus(prA, pr)
	assert.Equal(t, "UNKNOWN", s.Mergeable)
	assert.Equal(t, "UNKNOWN", s.MergeStateStatus)
	assert.Empty(t, s.ReviewDecision)
	assert.True(t, s.Draft)
}

// fakeGH answers `gh api graphql` with a response per call.
type fakeGH struct {
	mu      sync.Mutex
	calls   [][]string
	respond func(args []string) ([]byte, error)
}

func (f *fakeGH) run(_ context.Context, dir string, args ...string) ([]byte, error) {
	f.mu.Lock()
	f.calls = append(f.calls, args)
	f.mu.Unlock()
	if dir != "" {
		return nil, errors.New("gh api graphql must not depend on a directory")
	}
	return f.respond(args)
}

// prResponse is a GraphQL answer with the given aliases' pull requests.
func prResponse(remaining int, prs map[int]string) []byte {
	parts := []string{fmt.Sprintf(`"rateLimit":{"remaining":%d,"resetAt":"2026-12-01T11:00:00Z"}`, remaining)}
	for i, pr := range prs {
		parts = append(parts, fmt.Sprintf(`"p%d":%s`, i, pr))
	}
	return []byte(`{"data":{` + strings.Join(parts, ",") + `}}`)
}

const openPRJSON = `{"pullRequest":{"state":"OPEN","isDraft":false,"mergeable":"MERGEABLE","mergeStateStatus":"CLEAN","reviewDecision":null,"headRefOid":"abc","isInMergeQueue":false,"autoMergeRequest":null,"comments":{"totalCount":1},"reviewThreads":{"totalCount":0,"nodes":[]},"commits":{"nodes":[{"commit":{"statusCheckRollup":null}}]}}}`

func TestReadPRStatusesKeepsThePRsGitHubReturned(t *testing.T) {
	gh := &fakeGH{respond: func([]string) ([]byte, error) {
		// One PR failed: gh exits non-zero but prints the others.
		return prResponse(4000, map[int]string{0: openPRJSON, 1: "null"}), exitCodeError{code: 1}
	}}
	urls := []string{prA, "https://github.com/acme/gone/pull/1"}

	read := readPRStatuses(t.Context(), gh.run, urls)

	require.Contains(t, read.statuses, prA)
	assert.Equal(t, "OPEN", read.statuses[prA].State)
	assert.Equal(t, 1, read.statuses[prA].CommentCount)
	assert.NotContains(t, read.statuses, urls[1])
	assert.Equal(t, &rateLimit{remaining: 4000, resetAt: time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)}, read.rateLimit)
	assert.False(t, read.unavailable)
}

func TestReadPRStatusesBatches25PerCallAndKeepsTheLowestRateLimit(t *testing.T) {
	gh := &fakeGH{respond: func(args []string) ([]byte, error) {
		// The first batch reports fewer points left than the second.
		if strings.Contains(args[3], "$o24") {
			return prResponse(2000, map[int]string{0: openPRJSON}), nil
		}
		return prResponse(3000, map[int]string{0: openPRJSON}), nil
	}}
	var urls []string
	for i := range 30 {
		urls = append(urls, fmt.Sprintf("https://github.com/acme/a/pull/%d", i+1))
	}

	read := readPRStatuses(t.Context(), gh.run, urls)

	require.Len(t, gh.calls, 2)
	sizes := []int{(len(gh.calls[0]) - 4) / 6, (len(gh.calls[1]) - 4) / 6}
	assert.ElementsMatch(t, []int{25, 5}, sizes)
	assert.Contains(t, read.statuses, urls[0])
	assert.Contains(t, read.statuses, urls[25])
	assert.Equal(t, 2000, read.rateLimit.remaining)
}

func TestReadPRStatusesWithoutUsableGHIsUnavailable(t *testing.T) {
	tests := []struct {
		name string
		err  error
	}{
		{"gh not installed", &exec.Error{Name: "gh", Err: exec.ErrNotFound}},
		{"gh logged out", exitCodeError{code: ghAuthRequired}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gh := &fakeGH{respond: func([]string) ([]byte, error) { return nil, tt.err }}
			read := readPRStatuses(t.Context(), gh.run, []string{prA})
			assert.True(t, read.unavailable)
			assert.Empty(t, read.statuses)
		})
	}

	gh := &fakeGH{respond: func([]string) ([]byte, error) { return []byte("not json"), exitCodeError{code: 1} }}
	read := readPRStatuses(t.Context(), gh.run, []string{prA})
	assert.False(t, read.unavailable, "a failing GitHub is not a missing gh")
	assert.Empty(t, read.statuses)
}

func TestExecRunnerWithoutABinaryIsNotFound(t *testing.T) {
	_, err := execRunner("")(t.Context(), "")
	assert.True(t, ghUnavailable(err))
}
