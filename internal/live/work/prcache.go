package work

import (
	"context"
	"slices"
	"sync"
	"time"
)

const (
	// liveTTL is how long the status of an open or closed pull request (a
	// closed one can be reopened) stays current.
	liveTTL = 10 * time.Second
	// mergedTTL is how long a merged one does: it no longer changes what
	// a card shows.
	mergedTTL = 10 * time.Minute
	// retryAfter is how long a pull request is not read again after a
	// failed read.
	retryAfter = 60 * time.Second
	// maxStale is how long a status that could not be refreshed still
	// stands in, marked stale.
	maxStale = 60 * time.Minute
	// rateReserve is the GraphQL points left for the sessions' own `gh`
	// work (opening and merging pull requests): below it, statuses are not
	// read until the hourly budget refills.
	rateReserve = 1000
	// ghBackoff is how long gh is not run after it was found missing or
	// logged out.
	ghBackoff = 10 * time.Minute
)

// ghPause holds GitHub reads back while the hourly budget runs low or gh
// is missing or logged out. The status reads and the branch lookups share
// one: both spend the same budget.
type ghPause struct {
	mu    sync.Mutex
	until time.Time
}

func (p *ghPause) active(now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return now.Before(p.until)
}

// extend pauses until at least until.
func (p *ghPause) extend(until time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if until.After(p.until) {
		p.until = until
	}
}

func ttlOf(s PRStatus) time.Duration {
	if s.State == "MERGED" {
		return mergedTTL
	}
	return liveTTL
}

// prCache holds pull request statuses read from GitHub. Each is read at
// most once at a time (overlapping requests share the read) and again only
// once out of date. A status that could not be refreshed (GitHub failed,
// or the rate limit runs low) comes back with StaleFrom set, so nothing
// acts on it as if it were current.
type prCache struct {
	read  func(ctx context.Context, urls []string) prRead
	now   func() time.Time
	pause *ghPause

	mu       sync.Mutex
	entries  map[string]cachedPR
	failedAt map[string]time.Time
	inflight map[string]chan struct{}
}

type cachedPR struct {
	status PRStatus
	at     time.Time
}

// newPRCache returns a prCache whose reads hold back while pause is
// active, and which extends pause when GitHub says to.
func newPRCache(read func(ctx context.Context, urls []string) prRead, now func() time.Time, pause *ghPause) *prCache {
	return &prCache{
		read:     read,
		now:      now,
		pause:    pause,
		entries:  map[string]cachedPR{},
		failedAt: map[string]time.Time{},
		inflight: map[string]chan struct{}{},
	}
}

func (c *prCache) fresh(url string, now time.Time) bool {
	e, ok := c.entries[url]
	return ok && now.Sub(e.at) < ttlOf(e.status)
}

func (c *prCache) mayRead(url string, now time.Time) bool {
	failed, hasFailed := c.failedAt[url]
	_, running := c.inflight[url]
	return !c.pause.active(now) && !running && !c.fresh(url, now) &&
		(!hasFailed || now.Sub(failed) >= retryAfter)
}

// startRead reads urls in the background. The read is shared by every
// request waiting for one of them, so it starts from context.Background():
// one request's cancellation must not fail the others. readPRStatuses
// bounds each gh call with prReadTimeout. Called with c.mu held.
func (c *prCache) startRead(urls []string) {
	done := make(chan struct{})
	for _, url := range urls {
		c.inflight[url] = done
	}
	go func() {
		r := c.read(context.Background(), urls)
		at := c.now()
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, url := range urls {
			if s, ok := r.statuses[url]; ok {
				c.entries[url] = cachedPR{status: s, at: at}
				delete(c.failedAt, url)
			} else {
				c.failedAt[url] = at
			}
			delete(c.inflight, url)
		}
		if r.rateLimit != nil && r.rateLimit.remaining < rateReserve {
			c.pause.extend(r.rateLimit.resetAt)
		}
		if r.unavailable {
			c.pause.extend(at.Add(ghBackoff))
		}
		close(done)
	}()
}

func (c *prCache) view(url string, now time.Time) *PRStatus {
	e, ok := c.entries[url]
	if !ok || now.Sub(e.at) > maxStale {
		return nil
	}
	s := e.status
	if !c.fresh(url, now) {
		at := e.at
		s.StaleFrom = &at
	}
	return &s
}

// get returns the statuses of the given pull requests, reading the ones
// out of date first. A pull request without a status (never read, or too
// long unreadable) is missing from the result.
func (c *prCache) get(ctx context.Context, urls []string) (map[string]*PRStatus, error) {
	now := c.now()
	c.mu.Lock()
	for url, e := range c.entries {
		if now.Sub(e.at) > maxStale {
			delete(c.entries, url)
		}
	}
	for url, failed := range c.failedAt {
		if now.Sub(failed) >= retryAfter {
			delete(c.failedAt, url)
		}
	}
	var toRead []string
	for _, url := range urls {
		if c.mayRead(url, now) && !slices.Contains(toRead, url) {
			toRead = append(toRead, url)
		}
	}
	if len(toRead) > 0 {
		c.startRead(toRead)
	}
	waits := map[chan struct{}]bool{}
	for _, url := range urls {
		if done, ok := c.inflight[url]; ok {
			waits[done] = true
		}
	}
	c.mu.Unlock()

	for done := range waits {
		select {
		case <-done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	// Judged as of the request: a read during it is newer, so current; a
	// status that only expired while waiting for another read is not
	// stale.
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string]*PRStatus{}
	for _, url := range urls {
		if s := c.view(url, now); s != nil {
			out[url] = s
		}
	}
	return out, nil
}
