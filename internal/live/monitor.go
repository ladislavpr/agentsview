package live

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"sync"
	"time"
)

const (
	// DefaultInterval is how often a watched Monitor scans, and how old a
	// snapshot may be before Snapshot scans again.
	DefaultInterval = 2 * time.Second
	// scanTimeout bounds one scan, which runs detached from its callers.
	scanTimeout = 30 * time.Second
)

// Monitor scans on demand. It scans every interval only while someone
// subscribes, and stops when the last subscriber leaves; between
// subscriptions it does nothing. Scans are single-flighted: concurrent
// callers share one scan.
//
// This is per-watcher polling like internal/sessionwatch, not a poller.Job
// (docs/agents/background-work.md): the work exists only while a client
// watches, and poller jobs are fixed at daemon startup.
type Monitor struct {
	source   Source
	interval time.Duration
	now      func() time.Time
	// lifetime bounds every scan and the scan loop; the server passes its
	// base context.
	lifetime context.Context

	mu         sync.Mutex
	latest     Snapshot
	latestHash [sha256.Size]byte
	hasLatest  bool
	flight     *flight
	subs       map[*subscriber]struct{}
	stopLoop   context.CancelFunc
}

type flight struct {
	done chan struct{}
	snap Snapshot
	err  error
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

// NewMonitor returns a Monitor over source. lifetime ends all scanning.
func NewMonitor(lifetime context.Context, source Source, opts ...MonitorOption) *Monitor {
	m := &Monitor{
		source:   source,
		interval: DefaultInterval,
		now:      time.Now,
		lifetime: lifetime,
		subs:     map[*subscriber]struct{}{},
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
		f = &flight{done: make(chan struct{})}
		m.flight = f
		go m.runFlight(f)
	}
	m.mu.Unlock()
	select {
	case <-f.done:
		return f.snap, f.err
	case <-ctx.Done():
		return Snapshot{}, ctx.Err()
	}
}

func (m *Monitor) runFlight(f *flight) {
	// The scan is shared by every waiter, so no single waiter's context may
	// cancel it. It is bounded by scanTimeout and ends with the monitor's
	// lifetime.
	ctx, cancel := context.WithTimeout(m.lifetime, scanTimeout)
	defer cancel()
	snap, err := m.source.Scan(ctx)

	m.mu.Lock()
	if err == nil {
		m.publish(snap)
	} else if m.hasLatest {
		snap, err = m.latest, nil
	}
	f.snap, f.err = snap, err
	m.flight = nil
	m.mu.Unlock()
	close(f.done)
}

// publish stores a new snapshot and hands it to every subscriber whose last
// snapshot differs. The hash covers the sessions only, not the scan time.
// The caller holds m.mu.
func (m *Monitor) publish(snap Snapshot) {
	data, err := json.Marshal(snap.Sessions)
	if err != nil {
		return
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
}
