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
}

// Pending is a question waiting for the user.
type Pending struct {
	ID        string    `json:"id" doc:"ID to answer the question with"`
	SessionID string    `json:"session_id" doc:"Claude Code session ID the agent asks to resume"`
	Title     string    `json:"title,omitempty" doc:"The session's title from the server's own records (an override, or the archive's name for it); never text of the agent that asks"`
	Folder    string    `json:"folder" doc:"Folder the session would resume in"`
	ExpiresAt time.Time `json:"expires_at" doc:"When the question expires and the resume is refused"`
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
			ID: rand.Text(), SessionID: q.SessionID, Title: q.Title, Folder: q.Folder,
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
)

// ResumeInterval is how often agents may ask to resume a session.
const ResumeInterval = 5 * time.Second

// DeclineCooldown is how long agents may not ask again about a session
// the user declined.
const DeclineCooldown = 10 * time.Minute

// Gate paces agents' resumes: one every ResumeInterval, counted from the
// request and again from the user's answer, and none for a session the
// user declined within DeclineCooldown.
type Gate struct {
	mu       sync.Mutex
	last     time.Time
	declined map[string]time.Time
}

// NewGate returns a Gate.
func NewGate() *Gate {
	return &Gate{declined: map[string]time.Time{}}
}

// Begin lets an agent's resume of sessionID start, or says why not.
func (g *Gate) Begin(sessionID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	if !g.last.IsZero() && now.Sub(g.last) < ResumeInterval {
		return ErrTooSoon
	}
	for id, at := range g.declined {
		if now.Sub(at) >= DeclineCooldown {
			delete(g.declined, id)
		}
	}
	if _, ok := g.declined[sessionID]; ok {
		return ErrDeclined
	}
	g.last = now
	return nil
}

// Answered notes that the user answered about sessionID, or that the
// question ended without an answer: the interval counts from now, and a
// decline holds the session back for the cooldown.
func (g *Gate) Answered(sessionID string, declined bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	g.last = now
	if declined {
		g.declined[sessionID] = now
	}
}
