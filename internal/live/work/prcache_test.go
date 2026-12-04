package work

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	cacheA = "https://github.com/acme/a/pull/1"
	cacheB = "https://github.com/acme/b/pull/2"
)

var cacheStart = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func openStatus(url string) PRStatus {
	return PRStatus{URL: url, State: "OPEN", Checks: "passing", Mergeable: "MERGEABLE", MergeStateStatus: "CLEAN", HeadOID: "abc"}
}

// fakeClock is a settable clock.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// fakeReader is a GitHub that answers each PR with answer(url) (false: that
// PR failed) and records the calls.
type fakeReader struct {
	mu     sync.Mutex
	calls  [][]string
	answer func(url string) (PRStatus, bool)
	limit  *rateLimit
}

func (f *fakeReader) read(_ context.Context, urls []string) prRead {
	f.mu.Lock()
	f.calls = append(f.calls, append([]string(nil), urls...))
	answer, limit := f.answer, f.limit
	f.mu.Unlock()
	r := prRead{statuses: map[string]PRStatus{}, rateLimit: limit}
	for _, url := range urls {
		if s, ok := answer(url); ok {
			r.statuses[url] = s
		}
	}
	return r
}

func (f *fakeReader) setAnswer(answer func(url string) (PRStatus, bool)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answer = answer
}

func (f *fakeReader) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func answerOpen(url string) (PRStatus, bool) { return openStatus(url), true }
func answerNone(string) (PRStatus, bool)     { return PRStatus{}, false }

func newTestCache(answer func(string) (PRStatus, bool)) (*prCache, *fakeReader, *fakeClock) {
	reader := &fakeReader{answer: answer}
	clock := &fakeClock{now: cacheStart}
	return newPRCache(reader.read, clock.Now, &ghPause{}), reader, clock
}

func getStatuses(t *testing.T, c *prCache, urls ...string) map[string]*PRStatus {
	t.Helper()
	got, err := c.get(t.Context(), urls)
	require.NoError(t, err)
	return got
}

func stale(s PRStatus, at time.Time) *PRStatus {
	s.StaleFrom = &at
	return &s
}

func TestPRCacheReadsOutOfDatePRsInOneCallAndNotAgainWhileCurrent(t *testing.T) {
	c, reader, clock := newTestCache(answerOpen)

	assert.Equal(t, map[string]*PRStatus{cacheA: new(openStatus(cacheA)), cacheB: new(openStatus(cacheB))},
		getStatuses(t, c, cacheA, cacheB))
	clock.Advance(liveTTL - time.Millisecond)
	getStatuses(t, c, cacheA, cacheB)

	assert.Equal(t, [][]string{{cacheA, cacheB}}, reader.calls)
}

func TestPRCacheReadsOpenPRsAgainSoonAndMergedOnesMuchLater(t *testing.T) {
	c, reader, clock := newTestCache(func(url string) (PRStatus, bool) {
		s := openStatus(url)
		if url == cacheB {
			s.State = "MERGED"
		}
		return s, true
	})
	getStatuses(t, c, cacheA, cacheB)

	clock.Advance(liveTTL)
	getStatuses(t, c, cacheA, cacheB)
	clock.Advance(mergedTTL)
	getStatuses(t, c, cacheA, cacheB)

	assert.Equal(t, [][]string{{cacheA, cacheB}, {cacheA}, {cacheA, cacheB}}, reader.calls)
}

func TestPRCacheSharesAReadInFlight(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 2)
	reader := &fakeReader{answer: answerOpen}
	c := newPRCache(func(ctx context.Context, urls []string) prRead {
		started <- struct{}{}
		<-release
		return reader.read(ctx, urls)
	}, func() time.Time { return cacheStart }, &ghPause{})

	results := make([]map[string]*PRStatus, 2)
	var wg sync.WaitGroup
	wg.Go(func() { results[0] = getStatuses(t, c, cacheA) })
	<-started
	wg.Go(func() { results[1] = getStatuses(t, c, cacheA, cacheB) })
	<-started
	close(release)
	wg.Wait()

	assert.ElementsMatch(t, [][]string{{cacheA}, {cacheB}}, reader.calls)
	assert.Equal(t, new(openStatus(cacheA)), results[0][cacheA])
	assert.Equal(t, new(openStatus(cacheA)), results[1][cacheA])
	assert.Equal(t, new(openStatus(cacheB)), results[1][cacheB])
}

func TestPRCacheMarksAnUnrefreshedStatusStaleAndWaitsBeforeRetrying(t *testing.T) {
	c, reader, clock := newTestCache(answerOpen)
	getStatuses(t, c, cacheA)
	reader.setAnswer(answerNone)

	clock.Advance(liveTTL)
	assert.Equal(t, stale(openStatus(cacheA), cacheStart), getStatuses(t, c, cacheA)[cacheA])
	clock.Advance(retryAfter - time.Millisecond)
	assert.Equal(t, stale(openStatus(cacheA), cacheStart), getStatuses(t, c, cacheA)[cacheA])
	assert.Equal(t, 2, reader.callCount())

	reader.setAnswer(answerOpen)
	clock.Advance(time.Millisecond)
	assert.Equal(t, new(openStatus(cacheA)), getStatuses(t, c, cacheA)[cacheA])
	assert.Equal(t, 3, reader.callCount())
}

func TestPRCacheDropsAStatusTooOldToStandIn(t *testing.T) {
	c, reader, clock := newTestCache(answerOpen)
	getStatuses(t, c, cacheA)
	reader.setAnswer(answerNone)

	clock.Advance(maxStale + time.Millisecond)

	assert.Empty(t, getStatuses(t, c, cacheA, cacheB))
}

func TestPRCacheWithoutGHHasNoStatus(t *testing.T) {
	c := newPRCache(func(context.Context, []string) prRead {
		return prRead{statuses: map[string]PRStatus{}, unavailable: true}
	}, func() time.Time { return cacheStart }, &ghPause{})

	assert.Empty(t, getStatuses(t, c, cacheA))
}

func TestPRCacheWaitsTenMinutesAfterFindingGHUnusable(t *testing.T) {
	reader := &fakeReader{answer: answerNone}
	clock := &fakeClock{now: cacheStart}
	pause := &ghPause{}
	c := newPRCache(func(ctx context.Context, urls []string) prRead {
		r := reader.read(ctx, urls)
		r.unavailable = true
		return r
	}, clock.Now, pause)
	getStatuses(t, c, cacheA)

	// Past the retry after an ordinary failure, but gh is still missing.
	clock.Advance(retryAfter)
	getStatuses(t, c, cacheA, cacheB)
	assert.Equal(t, 1, reader.callCount())
	assert.True(t, pause.active(clock.Now()), "branch lookups pause too")

	clock.Advance(10*time.Minute - retryAfter)
	getStatuses(t, c, cacheA)
	assert.Equal(t, 2, reader.callCount())
}

func TestPRCachePausesUntilTheHourlyBudgetRefills(t *testing.T) {
	resetAt := cacheStart.Add(30 * time.Minute)
	c, reader, clock := newTestCache(answerOpen)
	reader.limit = &rateLimit{remaining: rateReserve - 1, resetAt: resetAt}
	getStatuses(t, c, cacheA)

	clock.Advance(liveTTL)
	assert.Equal(t, stale(openStatus(cacheA), cacheStart), getStatuses(t, c, cacheA)[cacheA])
	assert.Equal(t, 1, reader.callCount())

	clock.Advance(resetAt.Sub(cacheStart) - liveTTL)
	getStatuses(t, c, cacheA)
	assert.Equal(t, 2, reader.callCount())
}

func TestPRCacheReturnsWhenTheRequestIsCanceled(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	c := newPRCache(func(context.Context, []string) prRead {
		<-release
		return prRead{}
	}, func() time.Time { return cacheStart }, &ghPause{})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := c.get(ctx, []string{cacheA})
	assert.ErrorIs(t, err, context.Canceled)
}
