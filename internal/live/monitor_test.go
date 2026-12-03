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
