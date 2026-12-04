// Package approval asks the user, in the app, whether an agent may resume
// a past session: a question waits under an ID until a window of the app
// answers it, the agent gives up, or it expires. A question carries only
// what the server knows about the session; nothing an agent wrote reaches
// it. A Gate paces the agents that ask.
package approval

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// Timeout is how long a question waits for the user.
const Timeout = 60 * time.Second

var (
	// ErrNoApprover reports that no window of the app listens: nobody
	// could answer, so nothing is asked.
	ErrNoApprover = errors.New("no window of the app is open to ask the user")
	// ErrBusy reports a question already waiting for the user.
	ErrBusy = errors.New("another resume is waiting for the user's answer")
	// ErrExpired reports a question nobody answered in time.
	ErrExpired = errors.New("nobody answered in time; the session was not resumed")
	// ErrNotPending reports an answer to a question that no longer
	// waits: answered, withdrawn or expired.
	ErrNotPending = errors.New("this question no longer waits for an answer")
)

// Question is what the user is asked: an agent wants to resume the
// session SessionID in Folder.
type Question struct {
	SessionID string
	// Title names the session, from the server's own records; empty when
	// it has none.
	Title string
	// Folder is where the session would run.
	Folder string
	// LastActivity is when the session's transcript last changed.
	LastActivity time.Time
}

// Pending is a question waiting for the user.
type Pending struct {
	ID           string    `json:"id" doc:"ID to answer the question with"`
	SessionID    string    `json:"session_id" doc:"Claude Code session ID the agent asks to resume"`
	ShortID      string    `json:"short_id" doc:"The session ID's first 8 characters, as the Live view shows it"`
	Title        string    `json:"title,omitempty" doc:"The session's title from the server's own records: an override, or the archive's name for it, which the session's own first message or a rename may have set"`
	Folder       string    `json:"folder" doc:"Folder the session would resume in"`
	Project      string    `json:"project" doc:"The folder's last segment"`
	LastActivity time.Time `json:"last_activity" doc:"When the session's transcript last changed"`
	ExpiresAt    time.Time `json:"expires_at" doc:"When the question expires and the resume is refused"`
}

// Answer is the user's answer.
type Answer struct {
	Allow bool
	// DontAskAgain asks to resume without asking from now on; it counts
	// only with Allow.
	DontAskAgain bool
}

type question struct {
	Pending
	answer chan Answer
}

// Broker holds the questions and tells the app's windows about them.
// Questions wait one at a time.
type Broker struct {
	mu      sync.Mutex
	pending []*question
	subs    map[chan []Pending]struct{}
}

// NewBroker returns a Broker whose questions wait Timeout.
func NewBroker() *Broker {
	return &Broker{subs: map[chan []Pending]struct{}{}}
}

// Subscribe returns the questions now, then again each time they change,
// until ctx ends. A slow reader gets the latest list. While a window
// subscribes, Ask can ask.
func (b *Broker) Subscribe(ctx context.Context) <-chan []Pending {
	ch := make(chan []Pending, 1)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	ch <- b.listLocked()
	b.mu.Unlock()
	go func() {
		<-ctx.Done()
		b.mu.Lock()
		delete(b.subs, ch)
		close(ch)
		b.mu.Unlock()
	}()
	return ch
}

// List returns the questions waiting.
func (b *Broker) List() []Pending {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.listLocked()
}

func (b *Broker) listLocked() []Pending {
	list := make([]Pending, 0, len(b.pending))
	for _, q := range b.pending {
		list = append(list, q.Pending)
	}
	return list
}

// notifyLocked hands every subscriber the current list, replacing one it
// has not read yet.
func (b *Broker) notifyLocked() {
	list := b.listLocked()
	for ch := range b.subs {
		select {
		case <-ch:
		default:
		}
		ch <- list
	}
}

// Ask asks the user q and waits for the answer. It refuses at once when no
// window subscribes (ErrNoApprover) or another question waits (ErrBusy).
// It returns ErrExpired when nobody answered within the timeout, and ctx's
// error when the caller gave up; the question is withdrawn then.
func (b *Broker) Ask(ctx context.Context, q Question) (Answer, error) {
	b.mu.Lock()
	if len(b.subs) == 0 {
		b.mu.Unlock()
		return Answer{}, ErrNoApprover
	}
	if len(b.pending) > 0 {
		b.mu.Unlock()
		return Answer{}, ErrBusy
	}
	p := &question{
		Pending: Pending{
			ID: rand.Text(), SessionID: q.SessionID, ShortID: shortID(q.SessionID), Title: q.Title,
			Folder: q.Folder, Project: filepath.Base(q.Folder), LastActivity: q.LastActivity.UTC(),
			ExpiresAt: time.Now().Add(Timeout).UTC(),
		},
		answer: make(chan Answer, 1),
	}
	b.pending = append(b.pending, p)
	b.notifyLocked()
	b.mu.Unlock()

	timer := time.NewTimer(Timeout)
	defer timer.Stop()
	select {
	case a := <-p.answer:
		return a, nil
	case <-timer.C:
		if !b.withdraw(p) {
			return <-p.answer, nil
		}
		return Answer{}, ErrExpired
	case <-ctx.Done():
		if !b.withdraw(p) {
			return <-p.answer, nil
		}
		return Answer{}, ctx.Err()
	}
}

// shortID is a session ID's first 8 characters.
func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// Waiting reports whether the question id still waits for an answer.
func (b *Broker) Waiting(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.ContainsFunc(b.pending, func(q *question) bool { return q.ID == id })
}

// withdraw removes p, reporting false when an answer took it first.
func (b *Broker) withdraw(p *question) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	i := slices.Index(b.pending, p)
	if i < 0 {
		return false
	}
	b.pending = slices.Delete(b.pending, i, i+1)
	b.notifyLocked()
	return true
}

// Answer answers the question id; ErrNotPending when it no longer waits.
func (b *Broker) Answer(id string, a Answer) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	i := slices.IndexFunc(b.pending, func(q *question) bool { return q.ID == id })
	if i < 0 {
		return ErrNotPending
	}
	q := b.pending[i]
	b.pending = slices.Delete(b.pending, i, i+1)
	b.notifyLocked()
	q.answer <- a
	return nil
}

var (
	// ErrTooSoon reports an agent resume within the gate's interval of the
	// last one.
	ErrTooSoon = errors.New("agents may ask to resume one session every 5 seconds; try again in a moment")
	// ErrDeclined reports a session the user declined recently.
	ErrDeclined = errors.New("the user declined resuming this session a few minutes ago; ask them instead of retrying")
	// ErrBackingOff reports agents waiting after the user declined a
	// resume, whichever session it was.
	ErrBackingOff = errors.New("the user declined a resume recently, so agents wait before asking again; ask the user instead of retrying")
	// ErrTooMany reports agents that asked MaxResumes times within
	// ResumeWindow.
	ErrTooMany = errors.New("agents may ask to resume 3 sessions every 10 minutes")
)

// ResumeInterval is how often agents may ask to resume a session.
const ResumeInterval = 5 * time.Second

// DeclineCooldown is how long agents may not ask again about a session
// the user declined.
const DeclineCooldown = 10 * time.Minute

// After the user declines a resume, agents wait DeclineBackoff before they
// ask about any session again; each further decline doubles the wait, up
// to MaxDeclineBackoff, and an allow ends it.
const (
	DeclineBackoff    = time.Minute
	MaxDeclineBackoff = 30 * time.Minute
)

// Agents may ask to resume MaxResumes sessions within ResumeWindow.
const (
	MaxResumes   = 3
	ResumeWindow = 10 * time.Minute
)

// Outcome is how a question about a resume ended.
type Outcome int

const (
	// Unanswered: nobody answered (expired, withdrawn, or nobody to ask).
	Unanswered Outcome = iota
	// Allowed: the user allowed the resume.
	Allowed
	// Declined: the user declined it.
	Declined
)

// Gate paces agents' resumes, so that an agent cannot wear the user down
// with questions: one every ResumeInterval, counted from the request and
// again from the user's answer; MaxResumes within ResumeWindow; none for a
// session the user declined within DeclineCooldown; and none at all for a
// while after any decline (DeclineBackoff, doubling up to
// MaxDeclineBackoff, until the user allows one).
type Gate struct {
	mu       sync.Mutex
	last     time.Time
	declined map[string]time.Time
	// started holds when the resumes within ResumeWindow began.
	started []time.Time
	// backoff is the wait after the last decline; zero after an allow.
	backoff      time.Duration
	backoffUntil time.Time
}

// NewGate returns a Gate.
func NewGate() *Gate {
	return &Gate{declined: map[string]time.Time{}}
}

// Begin lets an agent's resume of sessionID start, or says why not. A
// refusal that ends at a known time says when.
func (g *Gate) Begin(sessionID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	if !g.last.IsZero() && now.Sub(g.last) < ResumeInterval {
		return ErrTooSoon
	}
	if now.Before(g.backoffUntil) {
		return fmt.Errorf("%w (try again in %s)", ErrBackingOff, g.backoffUntil.Sub(now).Round(time.Second))
	}
	for id, at := range g.declined {
		if now.Sub(at) >= DeclineCooldown {
			delete(g.declined, id)
		}
	}
	if _, ok := g.declined[sessionID]; ok {
		return ErrDeclined
	}
	g.started = slices.DeleteFunc(g.started, func(at time.Time) bool { return now.Sub(at) >= ResumeWindow })
	if len(g.started) >= MaxResumes {
		return fmt.Errorf("%w (try again in %s)", ErrTooMany, g.started[0].Add(ResumeWindow).Sub(now).Round(time.Second))
	}
	g.started = append(g.started, now)
	g.last = now
	return nil
}

// Answered notes how the question about sessionID ended: the interval
// counts from now; a decline holds the session back for the cooldown and
// every session for the backoff, which doubles with each decline in a row;
// an allow ends the backoff.
func (g *Gate) Answered(sessionID string, outcome Outcome) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	g.last = now
	switch outcome {
	case Allowed:
		g.backoff, g.backoffUntil = 0, time.Time{}
	case Declined:
		g.declined[sessionID] = now
		g.backoff = min(max(2*g.backoff, DeclineBackoff), MaxDeclineBackoff)
		g.backoffUntil = now.Add(g.backoff)
	case Unanswered:
	}
}
