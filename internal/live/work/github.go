package work

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// PRStatus is a pull request's state on GitHub.
type PRStatus struct {
	URL              string        `json:"url"`
	State            string        `json:"state" enum:"OPEN,MERGED,CLOSED"`
	Checks           string        `json:"checks" enum:"passing,failing,pending,none"`
	ReviewDecision   string        `json:"review_decision,omitempty" enum:"APPROVED,CHANGES_REQUESTED,REVIEW_REQUIRED" doc:"Empty when the repo needs no review"`
	Mergeable        string        `json:"mergeable" enum:"MERGEABLE,CONFLICTING,UNKNOWN"`
	MergeStateStatus string        `json:"merge_state_status" doc:"GitHub's merge state: BEHIND, BLOCKED, CLEAN, DIRTY, DRAFT, HAS_HOOKS, UNKNOWN or UNSTABLE"`
	ChecksDetail     *ChecksDetail `json:"checks_detail,omitempty"`
	// UnresolvedThreads counts threads past the first 100, which are not
	// read, as unresolved.
	UnresolvedThreads int    `json:"unresolved_threads"`
	CommentCount      int    `json:"comment_count"`
	HeadOID           string `json:"head_oid,omitempty" doc:"The commit the head pointed to when the status was read"`
	AutoMerge         bool   `json:"auto_merge" doc:"GitHub merges the pull request on its own once it can"`
	InMergeQueue      bool   `json:"in_merge_queue"`
	Draft             bool   `json:"draft"`
	// StaleFrom is set when GitHub could not be read since this status
	// went out of date: when it was read.
	StaleFrom *time.Time `json:"stale_from,omitempty" doc:"When the status was read, set when GitHub could not be read since it went out of date"`
}

// ChecksDetail counts a pull request's checks. Checks past the first 100,
// which are not read, count as pending.
type ChecksDetail struct {
	Total   int `json:"total"`
	Passing int `json:"passing"`
	Failing int `json:"failing"`
	Pending int `json:"pending"`
}

const (
	// prBatchSize is the PRs read in one GraphQL query. GitHub charges a
	// query by the connections it pages (about 3 per PR here, 100 to a
	// point), so a batch this size costs about one point of the 5000 an
	// hour.
	prBatchSize = 25
	// prReadTimeout bounds one `gh api graphql` call.
	prReadTimeout = 20 * time.Second
	// ghAuthRequired is gh's exit status when no account is logged in.
	ghAuthRequired = 4
)

// prURLExact is a GitHub pull request URL, nothing before or after it.
var prURLExact = regexp.MustCompile(`^https://github\.com/([\w.-]+)/([\w.-]+)/pull/(\d+)$`)

type prRef struct {
	owner, repo string
	number      int
}

// parsePRURL accepts only a whole GitHub pull request URL.
func parsePRURL(url string) (prRef, bool) {
	m := prURLExact.FindStringSubmatch(url)
	if m == nil {
		return prRef{}, false
	}
	n, err := strconv.Atoi(m[3])
	if err != nil {
		return prRef{}, false
	}
	return prRef{owner: m[1], repo: m[2], number: n}, true
}

// prLabel names a pull request as "repo#123".
func prLabel(url string) string {
	ref, ok := parsePRURL(url)
	if !ok {
		return url
	}
	return fmt.Sprintf("%s#%d", ref.repo, ref.number)
}

const prFields = `fragment Pr on PullRequest {
  state isDraft mergeable mergeStateStatus reviewDecision headRefOid isInMergeQueue
  autoMergeRequest { enabledAt }
  comments { totalCount }
  reviewThreads(first: 100) { totalCount nodes { isResolved } }
  commits(last: 1) { nodes { commit { statusCheckRollup { contexts(first: 100) {
    totalCount
    nodes { ... on CheckRun { status conclusion } ... on StatusContext { state } }
  } } } } }
}`

// prQueryArgs returns the `gh api graphql` arguments that read the given
// pull requests (one alias each: p0, p1, ...) and the rate limit left.
// Owners, repos and numbers go in as variables, never into the query text.
func prQueryArgs(prs []prRef) []string {
	vars := make([]string, len(prs))
	aliases := make([]string, len(prs))
	for i := range prs {
		vars[i] = fmt.Sprintf("$o%d: String!, $r%d: String!, $n%d: Int!", i, i, i)
		aliases[i] = fmt.Sprintf("p%d: repository(owner: $o%d, name: $r%d) { pullRequest(number: $n%d) { ...Pr } }", i, i, i, i)
	}
	query := "query(" + strings.Join(vars, ", ") + ") {\nrateLimit { remaining resetAt }\n" +
		strings.Join(aliases, "\n") + "\n}\n" + prFields
	args := []string{"api", "graphql", "-f", "query=" + query}
	for i, pr := range prs {
		// -f passes a string as is; -F types the number.
		args = append(args,
			"-f", fmt.Sprintf("o%d=%s", i, pr.owner),
			"-f", fmt.Sprintf("r%d=%s", i, pr.repo),
			"-F", fmt.Sprintf("n%d=%d", i, pr.number))
	}
	return args
}

type gqlCheck struct {
	Status     string  `json:"status"`
	Conclusion *string `json:"conclusion"`
	State      string  `json:"state"`
}

type gqlPR struct {
	State            string         `json:"state"`
	Mergeable        string         `json:"mergeable"`
	MergeStateStatus string         `json:"mergeStateStatus"`
	ReviewDecision   *string        `json:"reviewDecision"`
	HeadRefOID       string         `json:"headRefOid"`
	IsInMergeQueue   bool           `json:"isInMergeQueue"`
	IsDraft          bool           `json:"isDraft"`
	AutoMergeRequest jsontext.Value `json:"autoMergeRequest"`
	Comments         struct {
		TotalCount int `json:"totalCount"`
	} `json:"comments"`
	ReviewThreads struct {
		TotalCount int `json:"totalCount"`
		Nodes      []struct {
			IsResolved bool `json:"isResolved"`
		} `json:"nodes"`
	} `json:"reviewThreads"`
	Commits struct {
		Nodes []struct {
			Commit struct {
				StatusCheckRollup *struct {
					Contexts struct {
						TotalCount int        `json:"totalCount"`
						Nodes      []gqlCheck `json:"nodes"`
					} `json:"contexts"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
}

// SKIPPED and NEUTRAL are done: a path filter skipping half the matrix must
// not leave the checks pending.
var (
	passedChecks = map[string]bool{"SUCCESS": true, "SKIPPED": true, "NEUTRAL": true}
	failedChecks = map[string]bool{
		"FAILURE": true, "TIMED_OUT": true, "CANCELLED": true,
		"ACTION_REQUIRED": true, "STARTUP_FAILURE": true, "ERROR": true,
	}
)

// toPRStatus returns a pull request's status from its GraphQL fields.
// Threads or checks past the first 100 were not read: they count as
// unresolved and pending, so a PR with that many never looks ready to
// merge.
func toPRStatus(url string, pr gqlPR) PRStatus {
	var read []gqlCheck
	total := 0
	if len(pr.Commits.Nodes) > 0 {
		if rollup := pr.Commits.Nodes[0].Commit.StatusCheckRollup; rollup != nil {
			read, total = rollup.Contexts.Nodes, rollup.Contexts.TotalCount
		}
	}
	passing, failing := 0, 0
	for _, c := range read {
		result := c.State
		if c.Conclusion != nil {
			result = *c.Conclusion
		}
		switch {
		case passedChecks[result]:
			passing++
		case failedChecks[result]:
			failing++
		}
	}
	pending := total - passing - failing
	checks := "passing"
	switch {
	case total == 0:
		checks = "none"
	case failing > 0:
		checks = "failing"
	case pending > 0:
		checks = "pending"
	}

	unresolved := pr.ReviewThreads.TotalCount - len(pr.ReviewThreads.Nodes)
	for _, t := range pr.ReviewThreads.Nodes {
		if !t.IsResolved {
			unresolved++
		}
	}
	s := PRStatus{
		URL:               url,
		State:             pr.State,
		Checks:            checks,
		Mergeable:         orUnknown(pr.Mergeable),
		MergeStateStatus:  orUnknown(pr.MergeStateStatus),
		UnresolvedThreads: unresolved,
		CommentCount:      pr.Comments.TotalCount,
		HeadOID:           pr.HeadRefOID,
		AutoMerge:         pr.AutoMergeRequest.Kind() == '{',
		InMergeQueue:      pr.IsInMergeQueue,
		Draft:             pr.IsDraft,
	}
	if pr.ReviewDecision != nil {
		s.ReviewDecision = *pr.ReviewDecision
	}
	if total > 0 {
		s.ChecksDetail = &ChecksDetail{Total: total, Passing: passing, Failing: failing, Pending: pending}
	}
	return s
}

func orUnknown(s string) string {
	if s == "" {
		return "UNKNOWN"
	}
	return s
}

// prRead is the outcome of reading pull request statuses.
type prRead struct {
	// statuses maps a URL to its status; a PR GitHub did not return has
	// none.
	statuses map[string]PRStatus
	// rateLimit is the GraphQL points left this hour; nil when unknown.
	rateLimit *rateLimit
	// unavailable reports a gh that is missing or logged out.
	unavailable bool
}

type rateLimit struct {
	remaining int
	resetAt   time.Time
}

// ghUnavailable reports a gh that is not installed or has no account
// logged in: no pull request status, not an error.
func ghUnavailable(err error) bool {
	return errors.Is(err, exec.ErrNotFound) || exitCode(err) == ghAuthRequired
}

// readPRBatch reads one batch. A PR GitHub cannot return (deleted, no
// access) has no status; the others still count.
func readPRBatch(ctx context.Context, gh Runner, urls []string) prRead {
	prs := make([]prRef, len(urls))
	for i, url := range urls {
		prs[i], _ = parsePRURL(url)
	}
	ctx, cancel := context.WithTimeout(ctx, prReadTimeout)
	defer cancel()
	// With an error for one PR, gh exits non-zero but still prints the
	// data of the others.
	out, err := gh(ctx, "", prQueryArgs(prs)...)
	if err != nil && ghUnavailable(err) {
		return prRead{statuses: map[string]PRStatus{}, unavailable: true}
	}
	var resp struct {
		Data map[string]jsontext.Value `json:"data"`
	}
	_ = json.Unmarshal(out, &resp, lenient)
	read := prRead{statuses: map[string]PRStatus{}}
	for i, url := range urls {
		var alias struct {
			PullRequest *gqlPR `json:"pullRequest"`
		}
		raw, ok := resp.Data[fmt.Sprintf("p%d", i)]
		if !ok || raw.Kind() != '{' || json.Unmarshal(raw, &alias, lenient) != nil || alias.PullRequest == nil {
			continue
		}
		read.statuses[url] = toPRStatus(url, *alias.PullRequest)
	}
	var limit struct {
		Remaining *int   `json:"remaining"`
		ResetAt   string `json:"resetAt"`
	}
	if raw, ok := resp.Data["rateLimit"]; ok && raw.Kind() == '{' && json.Unmarshal(raw, &limit, lenient) == nil && limit.Remaining != nil {
		if resetAt, err := time.Parse(time.RFC3339, limit.ResetAt); err == nil {
			read.rateLimit = &rateLimit{remaining: *limit.Remaining, resetAt: resetAt}
		}
	}
	return read
}

// readPRStatuses reads the status of GitHub pull requests (URLs as
// parsePRURL accepts), prBatchSize per `gh` call.
func readPRStatuses(ctx context.Context, gh Runner, urls []string) prRead {
	var batches [][]string
	for i := 0; i < len(urls); i += prBatchSize {
		batches = append(batches, urls[i:min(i+prBatchSize, len(urls))])
	}
	reads := make([]prRead, len(batches))
	var wg sync.WaitGroup
	for i, batch := range batches {
		wg.Go(func() { reads[i] = readPRBatch(ctx, gh, batch) })
	}
	wg.Wait()
	out := prRead{statuses: map[string]PRStatus{}}
	for _, r := range reads {
		for url, s := range r.statuses {
			out.statuses[url] = s
		}
		if r.rateLimit != nil && (out.rateLimit == nil || r.rateLimit.remaining < out.rateLimit.remaining) {
			out.rateLimit = r.rateLimit
		}
		out.unavailable = out.unavailable || r.unavailable
	}
	return out
}
