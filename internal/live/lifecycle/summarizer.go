package lifecycle

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"go.kenn.io/agentsview/internal/live"
)

// Summarizer summarizes sessions with `claude -p`. A summary is kept until
// the session's transcript changes (path, size or modification time).
// Each session has at most one run at a time: requests for the transcript
// being summarized share that run, and a request for a newer transcript
// waits for it, then runs once for the newest. At most maxConcurrentRuns
// runs go at once; failures are not kept, so asking again retries.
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
		if e == nil || e.key != key && e.finished() {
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
		if e.key == key {
			return e.summary, e.err
		}
		// That run was for an older transcript; run for the newest.
	}
}

// run summarizes one transcript version and settles e.
func (z *Summarizer) run(sess live.Session, e *summaryEntry, mtime time.Time) {
	// Shared by every request for this transcript: one request going away
	// must not cancel it for the others. printTimeout bounds it.
	ctx, cancel := context.WithTimeout(context.Background(), printTimeout)
	defer cancel()
	e.summary, e.err = z.summarize(ctx, sess, mtime)
	if e.err != nil {
		z.mu.Lock()
		if z.entries[sess.ID] == e {
			delete(z.entries, sess.ID)
		}
		z.mu.Unlock()
	}
	close(e.done)
}

func (z *Summarizer) summarize(ctx context.Context, sess live.Session, mtime time.Time) (Summary, error) {
	select {
	case z.slots <- struct{}{}:
	case <-ctx.Done():
		return Summary{}, ctx.Err()
	}
	defer func() { <-z.slots }()

	messages, err := readConversation(sess.TranscriptPath)
	if err != nil {
		return Summary{}, err
	}
	excerpt := buildExcerpt(messages)
	if excerpt == "" {
		return Summary{}, ErrNoMessages
	}
	out, runErr := z.print.RunPrint(ctx, printArgs, buildUserMessage(sess, excerpt))
	structured, err := parsePrintOutput(out)
	if err != nil {
		if runErr != nil {
			return Summary{}, runErr
		}
		return Summary{}, err
	}
	phase, text, ok := parseSummary(structured)
	if !ok {
		return Summary{}, ErrInvalidSummary
	}
	return Summary{Phase: phase, Text: text, BasedOn: mtime.UTC(), GeneratedAt: z.now().UTC()}, nil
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
