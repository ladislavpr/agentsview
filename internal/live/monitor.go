package live

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"slices"
	"sync"
	"time"

	"go.kenn.io/agentsview/internal/live/work"
)

const (
	// DefaultInterval is how often a watched Monitor scans, and how old a
	// snapshot may be before Snapshot scans again.
	DefaultInterval = 2 * time.Second
	// scanTimeout bounds one scan, which runs detached from its callers.
	scanTimeout = 30 * time.Second
	// promptHold is the longest a session that was sent a prompt takes no
	// other, while no scan has shown it busy and then idle again.
	promptHold = 60 * time.Second
)

var (
	// ErrSessionNotFound reports a session ID no scan finds.
	ErrSessionNotFound = errors.New("no running session has this ID")
	// ErrNotIdle reports a session not idle at its prompt, or one still
	// taking the last prompt sent to it.
	ErrNotIdle = errors.New("the session is not idle at its prompt, so a typed prompt could answer something else")
)

// Monitor scans on demand. It scans every interval only while someone
// subscribes, and stops when the last subscriber leaves; between
// subscriptions it does nothing. Scans are single-flighted: concurrent
// callers share one scan.
//
// This is per-watcher polling like internal/sessionwatch, not a poller.Job
// (docs/agents/background-work.md): the work exists only while a client
// watches, and poller jobs are fixed at daemon startup.
//
// With a WorkTracker (WithWork), a second loop runs under the same rule:
// only while someone subscribes, it asks the tracker what the sessions of
// the latest snapshot work on, at most once per scan and never two at a
// time, and folds the answer into the snapshots. The tracker runs git and
// gh and may take many seconds, so the scans never wait for it: a snapshot
// carries the work last read, and new work is published (and sent to
// subscribers, as a change) when it arrives. The work is forgotten when
// the last subscriber leaves: nobody keeps it current then.
type Monitor struct {
	source   Source
	tracker  WorkTracker
	interval time.Duration
	now      func() time.Time
	// lifetime bounds every scan and the scan and work loops; the server
	// passes its base context.
	lifetime context.Context
	// workWake holds one token when a scan published since the work loop
	// last read the sessions.
	workWake chan struct{}

	mu         sync.Mutex
	latest     Snapshot
	latestHash [sha256.Size]byte
	hasLatest  bool
	// work is the work last read, by session ID.
	work   map[string]readWork
	flight *flight
	// flights counts the scans started.
	flights  uint64
	subs     map[*subscriber]struct{}
	stopLoop context.CancelFunc
	// prompted holds the sessions sent a prompt that no later scan has
	// shown busy and then idle again yet, by ID.
	prompted map[string]*promptMark
	// promptLocks serializes Prompt per session.
	promptLocks map[string]*promptLock
}

// readWork is a session's work and when its read started.
type readWork struct {
	work work.SessionWork
	at   time.Time
}

// promptMark is a prompt sent to a session.
type promptMark struct {
	// seq is the scans started before the prompt was sent: only later
	// ones show what the session does with it.
	seq     uint64
	at      time.Time
	sawBusy bool
}

type promptLock struct {
	held  chan struct{}
	users int
}

// WorkTracker tells what live sessions work on; *work.Tracker is one.
type WorkTracker interface {
	// Work returns each session's work, in the order given. It may take
	// seconds and fails only when ctx ends.
	Work(ctx context.Context, sessions []work.Session) ([]work.SessionWork, error)
	// Prune forgets what no session in live uses any more.
	Prune(live []work.Session)
}

type flight struct {
	done chan struct{}
	// seq numbers the scan among those started.
	seq  uint64
	snap Snapshot
	err  error
	// scanErr is the scan's own error; err is nil when an earlier
	// snapshot stood in.
	scanErr error
}

type subscriber struct {
	ch       chan Snapshot
	lastHash [sha256.Size]byte
}

// MonitorOption configures a Monitor.
type MonitorOption func(*Monitor)

// WithInterval sets the scan interval.
func WithInterval(d time.Duration) MonitorOption {
	return func(m *Monitor) { m.interval = d }
}

// WithClock sets the clock that decides whether a snapshot is fresh.
func WithClock(now func() time.Time) MonitorOption {
	return func(m *Monitor) { m.now = now }
}

// WithWork makes the monitor read what its sessions work on through
// tracker while someone subscribes, and put it in their Work.
func WithWork(tracker WorkTracker) MonitorOption {
	return func(m *Monitor) { m.tracker = tracker }
}

// NewMonitor returns a Monitor over source. lifetime ends all scanning.
func NewMonitor(lifetime context.Context, source Source, opts ...MonitorOption) *Monitor {
	m := &Monitor{
		source:      source,
		interval:    DefaultInterval,
		now:         time.Now,
		lifetime:    lifetime,
		workWake:    make(chan struct{}, 1),
		work:        map[string]readWork{},
		subs:        map[*subscriber]struct{}{},
		prompted:    map[string]*promptMark{},
		promptLocks: map[string]*promptLock{},
	}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

// Snapshot returns the latest snapshot, scanning first when it is older than
// the interval. When a scan fails after an earlier one succeeded, it returns
// the earlier snapshot, so clients keep their last list.
func (m *Monitor) Snapshot(ctx context.Context) (Snapshot, error) {
	m.mu.Lock()
	if m.hasLatest && m.now().Sub(m.latest.ScannedAt) < m.interval {
		snap := m.latest
		m.mu.Unlock()
		return snap, nil
	}
	m.mu.Unlock()
	return m.scan(ctx)
}

// Prompt types one prompt into a session idle at its prompt. It holds the
// session's prompt lock throughout, so two calls never both pass the
// check, and judges the session by a scan started after the call, never a
// cached snapshot. build makes the prompt from the session as scanned
// (its work included); send types it.
//
// ErrSessionNotFound reports a session the scan does not find; ErrNotIdle
// one not idle at its prompt, or one sent a prompt that no scan since has
// shown busy and then idle again, for up to promptHold: the session may
// not have started on that prompt yet, and text typed meanwhile could
// answer a permission prompt it shows next. Errors of build and send are
// returned as they are.
func (m *Monitor) Prompt(ctx context.Context, id string, build func(Session) (string, error), send func(context.Context, string) error) error {
	unlock, err := m.lockPrompt(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	snap, err := m.scanFresh(ctx)
	if err != nil {
		return err
	}
	idx := slices.IndexFunc(snap.Sessions, func(s Session) bool { return s.ID == id })
	if idx < 0 {
		return ErrSessionNotFound
	}
	sess := snap.Sessions[idx]
	if !work.CanTakePrompt(sess.PID, string(sess.Status)) || m.promptPending(id) {
		return ErrNotIdle
	}
	prompt, err := build(sess)
	if err != nil {
		return err
	}
	// Marked before sending: a send that fails halfway may have typed.
	m.mu.Lock()
	m.prompted[id] = &promptMark{seq: m.flights, at: m.now()}
	m.mu.Unlock()
	return send(ctx, prompt)
}

// lockPrompt takes the prompt lock of session id, waiting for it until
// ctx ends.
func (m *Monitor) lockPrompt(ctx context.Context, id string) (func(), error) {
	m.mu.Lock()
	l, ok := m.promptLocks[id]
	if !ok {
		l = &promptLock{held: make(chan struct{}, 1)}
		m.promptLocks[id] = l
	}
	l.users++
	m.mu.Unlock()
	leave := func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if l.users--; l.users == 0 {
			delete(m.promptLocks, id)
		}
	}
	select {
	case l.held <- struct{}{}:
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
	return func() {
		<-l.held
		leave()
	}, nil
}

// promptPending reports whether session id is still taking the last
// prompt sent to it.
func (m *Monitor) promptPending(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	mark, ok := m.prompted[id]
	if ok && m.now().Sub(mark.at) >= promptHold {
		delete(m.prompted, id)
		ok = false
	}
	return ok
}

// Subscribe returns a channel that receives the current snapshot and then
// each changed snapshot until ctx ends, when the channel closes. A slow
// reader gets only the newest snapshot.
func (m *Monitor) Subscribe(ctx context.Context) <-chan Snapshot {
	sub := &subscriber{ch: make(chan Snapshot, 1)}
	m.mu.Lock()
	m.subs[sub] = struct{}{}
	if m.hasLatest {
		sub.ch <- m.latest
		sub.lastHash = m.latestHash
	}
	if m.stopLoop == nil {
		loopCtx, stop := context.WithCancel(m.lifetime)
		m.stopLoop = stop
		go m.loop(loopCtx)
		if m.tracker != nil {
			go m.workLoop(loopCtx)
		}
	}
	m.mu.Unlock()
	context.AfterFunc(ctx, func() { m.unsubscribe(sub) })
	return sub.ch
}

func (m *Monitor) unsubscribe(sub *subscriber) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.subs[sub]; !ok {
		return
	}
	delete(m.subs, sub)
	close(sub.ch)
	if len(m.subs) == 0 && m.stopLoop != nil {
		m.stopLoop()
		m.stopLoop = nil
		// Nobody keeps the work current any more: a snapshot taken later
		// must not offer actions on what it was minutes ago.
		clear(m.work)
		if m.hasLatest {
			m.publish(m.latest)
		}
	}
}

func (m *Monitor) loop(ctx context.Context) {
	ticker := time.NewTicker(m.interval)
	defer ticker.Stop()
	for {
		// The error is the scan's or ctx's; a failed scan is retried on the
		// next tick and subscribers keep the last snapshot meanwhile.
		_, _ = m.scan(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// scan joins the scan in flight or starts one, and waits for it or ctx.
func (m *Monitor) scan(ctx context.Context) (Snapshot, error) {
	m.mu.Lock()
	f := m.flight
	if f == nil {
		f = m.startFlight()
	}
	m.mu.Unlock()
	select {
	case <-f.done:
		return f.snap, f.err
	case <-ctx.Done():
		return Snapshot{}, ctx.Err()
	}
}

// scanFresh returns the snapshot of a scan started after the call: it
// waits out a scan already in flight, and fails when its own scan does.
func (m *Monitor) scanFresh(ctx context.Context) (Snapshot, error) {
	m.mu.Lock()
	after := m.flights
	m.mu.Unlock()
	for {
		m.mu.Lock()
		f := m.flight
		if f == nil {
			f = m.startFlight()
		}
		m.mu.Unlock()
		select {
		case <-f.done:
		case <-ctx.Done():
			return Snapshot{}, ctx.Err()
		}
		if f.seq <= after {
			continue
		}
		if f.scanErr != nil {
			return Snapshot{}, f.scanErr
		}
		return f.snap, nil
	}
}

// startFlight starts a scan. The caller holds m.mu.
func (m *Monitor) startFlight() *flight {
	m.flights++
	f := &flight{done: make(chan struct{}), seq: m.flights}
	m.flight = f
	go m.runFlight(f)
	return f
}

func (m *Monitor) runFlight(f *flight) {
	// The scan is shared by every waiter, so no single waiter's context may
	// cancel it. It is bounded by scanTimeout and ends with the monitor's
	// lifetime.
	ctx, cancel := context.WithTimeout(m.lifetime, scanTimeout)
	defer cancel()
	snap, err := m.source.Scan(ctx)

	m.mu.Lock()
	f.scanErr = err
	if err == nil {
		snap = m.publish(snap)
		m.followPrompts(f.seq, snap.Sessions)
		select {
		case m.workWake <- struct{}{}:
		default:
		}
	} else if m.hasLatest {
		snap, err = m.latest, nil
	}
	f.snap, f.err = snap, err
	m.flight = nil
	m.mu.Unlock()
	close(f.done)
}

// followPrompts updates the prompts sent from scan seq's sessions: a
// prompt is done once a scan started after it shows its session busy
// and a later one idle again, or when the session is gone. The caller
// holds m.mu.
func (m *Monitor) followPrompts(seq uint64, sessions []Session) {
	now := m.now()
	for id, mark := range m.prompted {
		if now.Sub(mark.at) >= promptHold {
			delete(m.prompted, id)
			continue
		}
		if seq <= mark.seq {
			continue
		}
		idx := slices.IndexFunc(sessions, func(s Session) bool { return s.ID == id })
		switch {
		case idx < 0:
			delete(m.prompted, id)
		case !work.CanTakePrompt(sessions[idx].PID, string(sessions[idx].Status)):
			mark.sawBusy = true
		case mark.sawBusy:
			delete(m.prompted, id)
		}
	}
}

// workLoop reads the work of the latest snapshot's sessions after each
// scan, until ctx ends. Scans that publish while a read runs leave one
// wake-up, so reads never queue up behind a slow tracker. Each read prunes
// the tracker to the sessions it read, which forgets the ones that left.
func (m *Monitor) workLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.workWake:
		}
		m.mu.Lock()
		inputs := workInputs(m.latest.Sessions)
		readAt := m.now()
		m.mu.Unlock()
		works, err := m.tracker.Work(ctx, inputs)
		if err != nil {
			// Only an ended ctx fails Work: the last subscriber left.
			return
		}
		m.tracker.Prune(inputs)
		m.mu.Lock()
		if ctx.Err() != nil {
			// The last subscriber left (and cleared the work) while the
			// read finished.
			m.mu.Unlock()
			return
		}
		m.work = make(map[string]readWork, len(inputs))
		for i, in := range inputs {
			m.work[in.ID] = readWork{work: works[i], at: readAt}
		}
		if m.hasLatest {
			m.publish(m.latest)
		}
		m.mu.Unlock()
	}
}

// workInputs is what the tracker needs of each session.
func workInputs(sessions []Session) []work.Session {
	inputs := make([]work.Session, len(sessions))
	for i, s := range sessions {
		inputs[i] = work.Session{ID: s.ID, Cwd: s.Cwd, Branch: s.Branch, TranscriptPath: s.TranscriptPath}
	}
	return inputs
}

// publish puts the work last read into snap's sessions, stores the result
// and hands it to every subscriber whose last snapshot differs, and
// returns it. The hash covers the sessions (their work included), not the
// scan time. The caller holds m.mu.
func (m *Monitor) publish(snap Snapshot) Snapshot {
	snap.Sessions = m.withWork(snap.Sessions)
	data, err := json.Marshal(snap.Sessions)
	if err != nil {
		return snap
	}
	hash := sha256.Sum256(data)
	m.latest, m.latestHash, m.hasLatest = snap, hash, true
	for sub := range m.subs {
		if sub.lastHash == hash {
			continue
		}
		select {
		case <-sub.ch:
		default:
		}
		sub.ch <- snap
		sub.lastHash = hash
	}
	return snap
}

// withWork returns a copy of sessions with each one's work last read, or
// none. Without a tracker it returns sessions as they are. The caller
// holds m.mu.
func (m *Monitor) withWork(sessions []Session) []Session {
	if m.tracker == nil {
		return sessions
	}
	out := make([]Session, len(sessions))
	for i, s := range sessions {
		s.Work, s.WorkReadAt = nil, time.Time{}
		if r, ok := m.work[s.ID]; ok {
			w := r.work
			s.Work, s.WorkReadAt = &w, r.at
		}
		out[i] = s
	}
	return out
}
