package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"go.kenn.io/agentsview/internal/live"
)

const (
	// slotWait bounds how long a run waits for one of the
	// maxConcurrentRuns slots; printTimeout starts only once it has one.
	slotWait = 5 * time.Minute
	// failureBackoff is how long a session whose model call failed gets
	// that failure as its answer before the model is asked again, so a
	// claude that cannot run (logged out, offline) is not started on
	// every refresh.
	failureBackoff = 5 * time.Minute
)

// ErrSummariesBusy reports a run that found no free slot within slotWait.
var ErrSummariesBusy = errors.New("too many summaries are under way; try again later")

// Summarizer summarizes sessions with `claude -p`. A summary is kept until
// the session's transcript changes (path, size or modification time).
// Each session has at most one run at a time: requests for the transcript
// being summarized share that run, and a request for a newer transcript
// waits for it, then runs once for the newest. At most maxConcurrentRuns
// runs go at once. A failed model call is the session's answer for
// failureBackoff, whatever its transcript; other failures (no transcript,
// no messages yet, no free slot) are not kept, so asking again retries.
type Summarizer struct {
	print PrintRunner
	slots chan struct{}
	now   func() time.Time

	mu      sync.Mutex
	entries map[string]*summaryEntry
}

// transcriptKey identifies one version of a transcript.
type transcriptKey struct {
	path  string
	size  int64
	mtime int64
}

type summaryEntry struct {
	key  transcriptKey
	done chan struct{}
	// Set before done closes.
	summary Summary
	err     error
	// failedAt is when the model call failed; zero for a summary or a
	// failure that is not kept. Guarded by the Summarizer's mu.
	failedAt time.Time
}

func (e *summaryEntry) finished() bool {
	select {
	case <-e.done:
		return true
	default:
		return false
	}
}

// NewSummarizer returns a Summarizer that runs runner; summaries fail with
// ErrSummariesOff when runner is nil.
func NewSummarizer(runner PrintRunner) *Summarizer {
	return &Summarizer{
		print:   runner,
		slots:   make(chan struct{}, maxConcurrentRuns),
		now:     time.Now,
		entries: map[string]*summaryEntry{},
	}
}

// Summarize returns the session's summary, from the cache while its
// transcript is unchanged. The session comes from the live snapshot: its
// transcript path is discovery's, never a client's.
func (z *Summarizer) Summarize(ctx context.Context, sess live.Session) (Summary, error) {
	if z.print == nil {
		return Summary{}, ErrSummariesOff
	}
	if sess.TranscriptPath == "" {
		return Summary{}, ErrNoTranscript
	}
	for {
		info, err := os.Stat(sess.TranscriptPath)
		if err != nil || !info.Mode().IsRegular() {
			return Summary{}, ErrNoTranscript
		}
		key := transcriptKey{path: sess.TranscriptPath, size: info.Size(), mtime: info.ModTime().UnixNano()}

		z.mu.Lock()
		e := z.entries[sess.ID]
		backingOff := e != nil && !e.failedAt.IsZero() && z.now().Sub(e.failedAt) < failureBackoff
		if e == nil || e.finished() && !backingOff && (e.key != key || e.err != nil) {
			e = &summaryEntry{key: key, done: make(chan struct{})}
			z.entries[sess.ID] = e
			go z.run(sess, e, info.ModTime())
		}
		z.mu.Unlock()

		select {
		case <-e.done:
		case <-ctx.Done():
			return Summary{}, ctx.Err()
		}
		if e.key == key || backingOff {
			return e.summary, e.err
		}
		// That run was for an older transcript; run for the newest.
	}
}

// run summarizes one transcript version and settles e.
func (z *Summarizer) run(sess live.Session, e *summaryEntry, mtime time.Time) {
	summary, modelFailed, err := z.summarize(sess, mtime)
	z.mu.Lock()
	e.summary, e.err = summary, err
	switch {
	case modelFailed:
		e.failedAt = z.now()
	case err != nil && z.entries[sess.ID] == e:
		delete(z.entries, sess.ID)
	}
	z.mu.Unlock()
	close(e.done)
}

// summarize runs the model on the end of the session's conversation once a
// slot is free. modelFailed reports a failure of the model call itself.
// The run is shared by every request for this transcript, so no request's
// context bounds it: slotWait bounds the wait for a slot, printTimeout
// the model call.
func (z *Summarizer) summarize(sess live.Session, mtime time.Time) (_ Summary, modelFailed bool, _ error) {
	wait := time.NewTimer(slotWait)
	select {
	case z.slots <- struct{}{}:
		wait.Stop()
	case <-wait.C:
		return Summary{}, false, ErrSummariesBusy
	}
	defer func() { <-z.slots }()

	messages, err := readConversation(sess.TranscriptPath)
	if err != nil {
		return Summary{}, false, err
	}
	excerpt := buildExcerpt(messages)
	if excerpt == "" {
		return Summary{}, false, ErrNoMessages
	}
	ctx, cancel := context.WithTimeout(context.Background(), printTimeout)
	defer cancel()
	out, runErr := z.print.RunPrint(ctx, printArgs, buildUserMessage(sess, excerpt))
	structured, err := parsePrintOutput(out)
	if err != nil {
		if runErr != nil {
			return Summary{}, true, runErr
		}
		return Summary{}, true, err
	}
	phase, text, ok := parseSummary(structured)
	if !ok {
		return Summary{}, true, ErrInvalidSummary
	}
	return Summary{Phase: phase, Text: text, BasedOn: mtime.UTC(), GeneratedAt: z.now().UTC()}, false, nil
}

// Prune forgets the summaries of sessions that are no longer live.
func (z *Summarizer) Prune(live map[string]bool) {
	z.mu.Lock()
	defer z.mu.Unlock()
	for id, e := range z.entries {
		if !live[id] && e.finished() {
			delete(z.entries, id)
		}
	}
}

// Summaries summarizes the live sessions among ids, in parallel (at most
// maxConcurrentRuns model calls at once). IDs no live session has are left
// out; the summaries of sessions that are gone are forgotten.
func (s *Service) Summaries(ctx context.Context, ids []string) (map[string]SummaryResult, error) {
	if len(ids) == 0 || len(ids) > MaxSummaryIDs {
		return nil, ErrInvalidIDs
	}
	snap, err := s.sessions.Snapshot(ctx)
	if err != nil {
		return nil, fmt.Errorf("lifecycle: live sessions: %w", err)
	}
	liveIDs := make(map[string]bool, len(snap.Sessions))
	for _, sess := range snap.Sessions {
		liveIDs[sess.ID] = true
	}
	s.summaries.Prune(liveIDs)

	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	results := map[string]SummaryResult{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, sess := range snap.Sessions {
		if !wanted[sess.ID] {
			continue
		}
		wanted[sess.ID] = false // one result per ID
		wg.Go(func() {
			summary, err := s.summaries.Summarize(ctx, sess)
			result := SummaryResult{Summary: &summary}
			if err != nil {
				result = SummaryResult{Error: err.Error()}
			}
			mu.Lock()
			results[sess.ID] = result
			mu.Unlock()
		})
	}
	wg.Wait()
	return results, nil
}
