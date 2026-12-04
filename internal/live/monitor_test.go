package live

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/live/work"
)

// fakeSource returns the sessions set by set, counting scans. A scan waits
// for gate when one is set.
type fakeSource struct {
	mu       sync.Mutex
	scans    int
	sessions []Session
	err      error
	gate     chan struct{}
}

func (f *fakeSource) Scan(ctx context.Context) (Snapshot, error) {
	f.mu.Lock()
	f.scans++
	gate, sessions, err := f.gate, f.sessions, f.err
	f.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return Snapshot{}, ctx.Err()
		}
	}
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{Sessions: sessions, ScannedAt: time.Now()}, nil
}

func (f *fakeSource) set(sessions []Session, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sessions, f.err = sessions, err
}

func (f *fakeSource) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.scans
}

func session(id string, status Status) Session {
	return Session{ID: id, Status: status, Preview: Preview{LastTools: []ToolUse{}}}
}

func TestMonitorSnapshotScansOnlyWhenOld(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fakeSource{sessions: []Session{session("a", StatusIdle)}}
		m := NewMonitor(t.Context(), src)

		snap, err := m.Snapshot(t.Context())
		require.NoError(t, err)
		assert.Equal(t, []Session{session("a", StatusIdle)}, snap.Sessions)

		time.Sleep(DefaultInterval / 2)
		_, err = m.Snapshot(t.Context())
		require.NoError(t, err)
		assert.Equal(t, 1, src.count(), "a fresh snapshot is reused")

		time.Sleep(DefaultInterval)
		_, err = m.Snapshot(t.Context())
		require.NoError(t, err)
		assert.Equal(t, 2, src.count())
	})
}

func TestMonitorSingleFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		src := &fakeSource{sessions: []Session{session("a", StatusIdle)}, gate: gate}
		m := NewMonitor(t.Context(), src)

		var wg sync.WaitGroup
		for range 3 {
			wg.Go(func() {
				_, err := m.Snapshot(t.Context())
				assert.NoError(t, err)
			})
		}
		synctest.Wait()
		close(gate)
		wg.Wait()
		assert.Equal(t, 1, src.count())
	})
}

func TestMonitorKeepsLastSnapshotWhenAScanFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fakeSource{err: errors.New("ps failed")}
		m := NewMonitor(t.Context(), src)

		_, err := m.Snapshot(t.Context())
		require.Error(t, err, "nothing to fall back to")

		src.set([]Session{session("a", StatusIdle)}, nil)
		_, err = m.Snapshot(t.Context())
		require.NoError(t, err)

		src.set(nil, errors.New("ps failed"))
		time.Sleep(DefaultInterval)
		snap, err := m.Snapshot(t.Context())
		require.NoError(t, err)
		assert.Equal(t, []Session{session("a", StatusIdle)}, snap.Sessions)
	})
}

func TestMonitorSubscribeSendsChangesOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fakeSource{sessions: []Session{session("a", StatusIdle)}}
		m := NewMonitor(t.Context(), src)
		ctx, cancel := context.WithCancel(t.Context())
		updates := m.Subscribe(ctx)

		first := <-updates
		assert.Equal(t, []Session{session("a", StatusIdle)}, first.Sessions)

		// Unchanged scans are not sent.
		time.Sleep(3 * DefaultInterval)
		synctest.Wait()
		assert.Equal(t, 4, src.count())
		select {
		case snap := <-updates:
			require.FailNowf(t, "unexpected update", "%v", snap)
		default:
		}

		src.set([]Session{session("a", StatusWorking)}, nil)
		time.Sleep(DefaultInterval)
		synctest.Wait()
		changed := <-updates
		assert.Equal(t, []Session{session("a", StatusWorking)}, changed.Sessions)

		// The last subscriber leaving stops the scanning.
		cancel()
		synctest.Wait()
		_, open := <-updates
		assert.False(t, open)
		scans := src.count()
		time.Sleep(5 * DefaultInterval)
		synctest.Wait()
		assert.Equal(t, scans, src.count())
	})
}

func TestMonitorNewSubscriberGetsTheLatestSnapshot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fakeSource{sessions: []Session{session("a", StatusIdle)}}
		m := NewMonitor(t.Context(), src)
		first := m.Subscribe(t.Context())
		<-first

		second := m.Subscribe(t.Context())
		snap := <-second
		assert.Equal(t, []Session{session("a", StatusIdle)}, snap.Sessions)
		assert.Equal(t, 1, src.count(), "the second subscriber joins the running loop")
	})
}

// fakeTracker answers each session's work from works, by ID, recording its
// calls and prunes. Work waits for gate when one is set.
type fakeTracker struct {
	mu     sync.Mutex
	works  map[string]work.SessionWork
	calls  int
	gate   chan struct{}
	pruned [][]string
	ended  bool // a call saw its ctx end
}

func (f *fakeTracker) Work(ctx context.Context, sessions []work.Session) ([]work.SessionWork, error) {
	f.mu.Lock()
	f.calls++
	gate := f.gate
	f.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			f.mu.Lock()
			f.ended = true
			f.mu.Unlock()
			return nil, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]work.SessionWork, len(sessions))
	for i, s := range sessions {
		out[i] = f.works[s.ID]
	}
	return out, nil
}

func (f *fakeTracker) Prune(live []work.Session) {
	ids := []string{}
	for _, s := range live {
		ids = append(ids, s.ID)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pruned = append(f.pruned, ids)
}

func (f *fakeTracker) setWork(id string, w work.SessionWork) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.works[id] = w
}

func (f *fakeTracker) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func repoWork(branch string) work.SessionWork {
	return work.SessionWork{Root: "/repo", Branch: branch, Repos: []work.RepoRef{}, Changes: []work.RepoChanges{},
		PRs: []work.SessionPR{}, Unpushed: []work.RepoRef{}}
}

// works lists each session's work, nil where it has none.
func works(snap Snapshot) map[string]*work.SessionWork {
	out := map[string]*work.SessionWork{}
	for _, s := range snap.Sessions {
		out[s.ID] = s.Work
	}
	return out
}

func noUpdate(t *testing.T, updates <-chan Snapshot) {
	t.Helper()
	select {
	case snap := <-updates:
		require.FailNowf(t, "unexpected update", "%v", snap)
	default:
	}
}

func TestMonitorReadsWorkOnlyWhileSubscribed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fakeSource{sessions: []Session{session("a", StatusIdle)}}
		tracker := &fakeTracker{works: map[string]work.SessionWork{"a": repoWork("main")}}
		m := NewMonitor(t.Context(), src, WithWork(tracker))

		for range 3 {
			snap, err := m.Snapshot(t.Context())
			require.NoError(t, err)
			assert.Equal(t, map[string]*work.SessionWork{"a": nil}, works(snap), "no work is read without a subscriber")
			time.Sleep(DefaultInterval)
		}
		synctest.Wait()
		assert.Zero(t, tracker.callCount())

		ctx, cancel := context.WithCancel(t.Context())
		updates := m.Subscribe(ctx)
		synctest.Wait()
		want := repoWork("main")
		assert.Equal(t, map[string]*work.SessionWork{"a": &want}, works(<-updates))
		snap, err := m.Snapshot(t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]*work.SessionWork{"a": &want}, works(snap), "snapshots carry the work")

		cancel()
		synctest.Wait()
		calls := tracker.callCount()
		time.Sleep(5 * DefaultInterval)
		synctest.Wait()
		assert.Equal(t, calls, tracker.callCount(), "the last subscriber leaving stops the work reads")
	})
}

func TestMonitorSendsAnUpdateWhenWorkChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fakeSource{sessions: []Session{session("a", StatusIdle)}}
		tracker := &fakeTracker{works: map[string]work.SessionWork{"a": repoWork("main")}}
		m := NewMonitor(t.Context(), src, WithWork(tracker))
		updates := m.Subscribe(t.Context())
		synctest.Wait()
		<-updates

		// Unchanged work after more scans sends nothing.
		time.Sleep(3 * DefaultInterval)
		synctest.Wait()
		assert.Greater(t, tracker.callCount(), 1)
		noUpdate(t, updates)

		tracker.setWork("a", repoWork("feature"))
		time.Sleep(DefaultInterval)
		synctest.Wait()
		changed := <-updates
		want := repoWork("feature")
		assert.Equal(t, map[string]*work.SessionWork{"a": &want}, works(changed))
		assert.Equal(t, StatusIdle, changed.Sessions[0].Status)
	})
}

func TestMonitorScansWhileWorkIsSlow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fakeSource{sessions: []Session{session("a", StatusIdle)}}
		gate := make(chan struct{})
		tracker := &fakeTracker{works: map[string]work.SessionWork{"a": repoWork("main")}, gate: gate}
		m := NewMonitor(t.Context(), src, WithWork(tracker))
		ctx, cancel := context.WithCancel(t.Context())
		updates := m.Subscribe(ctx)
		synctest.Wait()
		assert.Equal(t, map[string]*work.SessionWork{"a": nil}, works(<-updates))

		// The tracker is stuck; scans go on every interval and changes
		// still reach the subscriber.
		src.set([]Session{session("a", StatusWorking)}, nil)
		time.Sleep(DefaultInterval)
		synctest.Wait()
		changed := <-updates
		assert.Equal(t, StatusWorking, changed.Sessions[0].Status)
		time.Sleep(3 * DefaultInterval)
		synctest.Wait()
		assert.Equal(t, 5, src.count())
		assert.Equal(t, 1, tracker.callCount(), "reads never pile up behind a slow one")

		close(gate)
		synctest.Wait()
		want := repoWork("main")
		assert.Equal(t, map[string]*work.SessionWork{"a": &want}, works(<-updates))

		// A read in flight ends with the last subscriber.
		tracker.mu.Lock()
		tracker.gate = make(chan struct{})
		tracker.mu.Unlock()
		time.Sleep(DefaultInterval)
		synctest.Wait()
		cancel()
		synctest.Wait()
		tracker.mu.Lock()
		defer tracker.mu.Unlock()
		assert.True(t, tracker.ended)
	})
}

func TestMonitorPrunesSessionsThatLeft(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &fakeSource{sessions: []Session{session("a", StatusIdle), session("b", StatusIdle)}}
		tracker := &fakeTracker{works: map[string]work.SessionWork{"a": repoWork("main"), "b": repoWork("fix")}}
		m := NewMonitor(t.Context(), src, WithWork(tracker))
		updates := m.Subscribe(t.Context())
		synctest.Wait()
		wantA, wantB := repoWork("main"), repoWork("fix")
		assert.Equal(t, map[string]*work.SessionWork{"a": &wantA, "b": &wantB}, works(<-updates))

		src.set([]Session{session("a", StatusIdle)}, nil)
		time.Sleep(DefaultInterval)
		synctest.Wait()
		assert.Equal(t, map[string]*work.SessionWork{"a": &wantA}, works(<-updates))
		tracker.mu.Lock()
		defer tracker.mu.Unlock()
		assert.Equal(t, []string{"a"}, tracker.pruned[len(tracker.pruned)-1], "the tracker forgets b")
	})
}
