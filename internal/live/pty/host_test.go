package pty

import (
	"context"
	"fmt"
	"io"
	"os"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeProcess is a command in a pty that a test drives: it emits output,
// exits, and records input, sizes and signals.
type fakeProcess struct {
	tty string
	pid int

	out    chan []byte
	exit   chan int
	closed chan struct{}

	mu       sync.Mutex
	written  []string
	size     [2]int
	hungUp   bool
	killed   bool
	exitOnce sync.Once
	stopOnce sync.Once
}

func newFakeProcess(n int) *fakeProcess {
	return &fakeProcess{
		tty:    fmt.Sprintf("/dev/ttys%03d", n),
		pid:    100 + n,
		out:    make(chan []byte),
		exit:   make(chan int, 1),
		closed: make(chan struct{}),
	}
}

// emit hands output to the host's reader and waits until it took it.
func (p *fakeProcess) emit(s string) { p.out <- []byte(s) }

// exitWith ends the output and the process.
func (p *fakeProcess) exitWith(code int) {
	p.exitOnce.Do(func() {
		close(p.out)
		p.exit <- code
	})
}

func (p *fakeProcess) Read(b []byte) (int, error) {
	select {
	case data, ok := <-p.out:
		if !ok {
			return 0, io.EOF
		}
		return copy(b, data), nil
	case <-p.closed:
		return 0, os.ErrClosed
	}
}

func (p *fakeProcess) Write(b []byte, _ time.Time) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.written = append(p.written, string(b))
	return len(b), nil
}

func (p *fakeProcess) TTY() string { return p.tty }
func (p *fakeProcess) PID() int    { return p.pid }

func (p *fakeProcess) Resize(cols, rows int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.size = [2]int{cols, rows}
	return nil
}

func (p *fakeProcess) Hangup() {
	p.mu.Lock()
	p.hungUp = true
	p.mu.Unlock()
	p.CloseMaster()
	p.exitOnce.Do(func() { p.exit <- -1 })
}

func (p *fakeProcess) Kill() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.killed = true
}

func (p *fakeProcess) CloseMaster() { p.stopOnce.Do(func() { close(p.closed) }) }

func (p *fakeProcess) Wait() int { return <-p.exit }

func (p *fakeProcess) signals() (hungUp, killed bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.hungUp, p.killed
}

type spawned struct {
	argv []string
	dir  string
	env  []string
	cols int
	rows int
}

// fakeHost is a Host whose terminals are fake processes.
type fakeHost struct {
	*Host
	mu      sync.Mutex
	procs   []*fakeProcess
	spawned []spawned
}

func newFakeHost(t *testing.T, cfg Config) *fakeHost {
	t.Helper()
	if cfg.Env == nil {
		cfg.Env = []string{"PATH=/usr/bin", "SHELL=/bin/zsh"}
	}
	f := &fakeHost{Host: New(cfg)}
	f.start = func(_ context.Context, argv []string, dir string, env []string, cols, rows int) (process, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		p := newFakeProcess(len(f.procs))
		f.procs = append(f.procs, p)
		f.spawned = append(f.spawned, spawned{argv, dir, env, cols, rows})
		return p, nil
	}
	t.Cleanup(func() {
		assert.NoError(t, f.Shutdown(context.WithoutCancel(t.Context())))
	})
	return f
}

func (f *fakeHost) proc(i int) *fakeProcess {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.procs[i]
}

func (f *fakeHost) open(t *testing.T) Info {
	t.Helper()
	info, err := f.Open(t.Context(), OpenRequest{Command: "claude", Cwd: t.TempDir(), Title: "repo"})
	require.NoError(t, err)
	return info
}

// received returns the events delivered so far.
func received(ch <-chan Event) []Event {
	var events []Event
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return events
			}
			events = append(events, ev)
		default:
			return events
		}
	}
}

func output(start int64, s string) Event {
	return Event{Kind: EventOutput, Output: []byte(s), Start: start}
}

func TestOpenRunsTheCommandInTheLoginShell(t *testing.T) {
	f := newFakeHost(t, Config{})
	dir := t.TempDir()
	info, err := f.Open(t.Context(), OpenRequest{Command: "claude --resume x", Cwd: dir, Title: "repo"})
	require.NoError(t, err)

	require.Len(t, f.spawned, 1)
	s := f.spawned[0]
	assert.Equal(t, []string{"/bin/zsh", "-l", "-i", "-c", "claude --resume x"}, s.argv, "$SHELL from the environment")
	assert.Equal(t, dir, s.dir)
	assert.Equal(t, [2]int{120, 32}, [2]int{s.cols, s.rows})
	assert.Contains(t, s.env, "TERM=xterm-256color")
	assert.NotEmpty(t, info.ID)
	assert.Equal(t, "/dev/ttys000", info.TTY)
	assert.Equal(t, 100, info.PID)
	assert.Equal(t, "repo", info.Title)
	assert.False(t, info.Exited)
}

func TestOpenRefusesBadRequests(t *testing.T) {
	f := newFakeHost(t, Config{Shell: "/bin/sh"})
	file, err := os.CreateTemp(t.TempDir(), "file")
	require.NoError(t, err)
	require.NoError(t, file.Close())
	tests := []struct {
		name string
		req  OpenRequest
		want error
	}{
		{"no command", OpenRequest{Cwd: t.TempDir()}, ErrNoCommand},
		{"relative folder", OpenRequest{Command: "claude", Cwd: "repo"}, ErrBadFolder},
		{"missing folder", OpenRequest{Command: "claude", Cwd: t.TempDir() + "/nope"}, ErrBadFolder},
		{"a file", OpenRequest{Command: "claude", Cwd: file.Name()}, ErrBadFolder},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := f.Open(t.Context(), tt.req)
			assert.ErrorIs(t, err, tt.want)
		})
	}
	assert.Empty(t, f.spawned)
}

func TestOutputIsBatchedAndReplayedWithOffsets(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeHost(t, Config{})
		info := f.open(t)
		p := f.proc(0)
		live, err := f.Attach(info.ID, 0)
		require.NoError(t, err)
		defer live.Detach()

		p.emit("ab")
		p.emit("c")
		time.Sleep(DefaultFlushInterval)
		synctest.Wait()
		p.emit("de")
		synctest.Wait()
		assert.Equal(t, []Event{output(0, "abc")}, received(live.Events), "one batch per interval")

		// Attaching sends what is pending first, so the replay and the
		// events meet exactly.
		late, err := f.Attach(info.ID, 0)
		require.NoError(t, err)
		defer late.Detach()
		assert.Equal(t, "abcde", string(late.Replay))
		assert.Equal(t, int64(0), late.Start)
		assert.Equal(t, int64(5), late.Info.End)
		assert.Equal(t, []Event{output(3, "de")}, received(live.Events))
		assert.Empty(t, received(late.Events))

		resumed, err := f.Attach(info.ID, 4)
		require.NoError(t, err)
		defer resumed.Detach()
		assert.Equal(t, "e", string(resumed.Replay), "a client that has output up to 4 gets the rest")
		assert.Equal(t, int64(4), resumed.Start)
	})
}

func TestOnlyTheNewestOutputIsKept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeHost(t, Config{MaxBuffer: 4})
		info := f.open(t)
		p := f.proc(0)
		for _, chunk := range []string{"aa", "bb", "cc"} {
			p.emit(chunk)
			time.Sleep(DefaultFlushInterval)
		}
		a, err := f.Attach(info.ID, 0)
		require.NoError(t, err)
		defer a.Detach()
		assert.Equal(t, "bbcc", string(a.Replay))
		assert.Equal(t, int64(2), a.Start, "the replay starts later than asked: older output is gone")
	})
}

func TestInputAndResizeReachARunningTerminalOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeHost(t, Config{})
		info := f.open(t)
		p := f.proc(0)

		require.NoError(t, f.Write(t.Context(), info.ID, []byte("hi\r")))
		require.NoError(t, f.Resize(info.ID, 99_999, 0))
		assert.Equal(t, []string{"hi\r"}, p.written)
		assert.Equal(t, [2]int{500, 1}, p.size, "clamped")
		require.ErrorIs(t, f.Write(t.Context(), "nope", []byte("x")), ErrNotFound)
		require.ErrorIs(t, f.Resize("nope", 80, 24), ErrNotFound)

		p.exitWith(0)
		synctest.Wait()
		require.ErrorIs(t, f.Write(t.Context(), info.ID, []byte("x")), ErrEnded)
		assert.ErrorIs(t, f.Resize(info.ID, 80, 24), ErrEnded)
	})
}

func TestExitComesAfterTheLastOutputAndEndedTerminalsAreForgotten(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var leases, ended int
		f := newFakeHost(t, Config{BeginWork: func() (func(), bool) {
			leases++
			return func() { ended++ }, true
		}})
		info := f.open(t)
		p := f.proc(0)
		a, err := f.Attach(info.ID, 0)
		require.NoError(t, err)
		assert.Equal(t, 1, leases, "a running terminal holds the server")

		p.emit("bye")
		p.exitWith(3)
		synctest.Wait()
		assert.Equal(t, []Event{output(0, "bye"), {Kind: EventExit, ExitCode: 3}}, received(a.Events))
		assert.Equal(t, 1, ended, "an ended terminal lets the server go idle")

		ended2, err := f.Attach(info.ID, 0)
		require.NoError(t, err)
		assert.True(t, ended2.Info.Exited, "an ended terminal says so before its replay")
		assert.Equal(t, 3, ended2.Info.ExitCode)
		assert.Equal(t, "bye", string(ended2.Replay))
		_, running := f.TerminalByTTY(info.TTY)
		assert.False(t, running)
		assert.False(t, f.IsRunning(info.ID))
		assert.Len(t, f.List(), 1)

		time.Sleep(DefaultEndedTTL)
		synctest.Wait()
		_, ok := f.Get(info.ID)
		assert.False(t, ok)
		assert.Equal(t, []Event{{Kind: EventClosed}}, received(a.Events))
		_, open := <-a.Events
		assert.False(t, open)
		hungUp, killed := p.signals()
		assert.False(t, hungUp, "an ended terminal is not signalled")
		assert.False(t, killed)
	})
}

func TestCloseHangsUpARunningTerminal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeHost(t, Config{})
		info := f.open(t)
		p := f.proc(0)
		a, err := f.Attach(info.ID, 0)
		require.NoError(t, err)

		assert.True(t, f.Close(info.ID))
		synctest.Wait()
		hungUp, killed := p.signals()
		assert.True(t, hungUp)
		assert.False(t, killed, "the shell exited after the hangup")
		assert.Equal(t, []Event{{Kind: EventClosed}}, received(a.Events))
		assert.False(t, f.Close(info.ID))
		_, err = f.Attach(info.ID, 0)
		assert.ErrorIs(t, err, ErrNotFound)
	})
}

// stubbornProcess ignores the hangup until it is killed.
type stubbornProcess struct{ *fakeProcess }

func (p stubbornProcess) Hangup() {
	p.mu.Lock()
	p.hungUp = true
	p.mu.Unlock()
}

func (p stubbornProcess) Kill() {
	p.fakeProcess.Kill()
	p.exitWith(-1)
}

func TestCloseKillsWhatTheHangupLeft(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeHost(t, Config{})
		p := newFakeProcess(0)
		f.start = func(context.Context, []string, string, []string, int, int) (process, error) {
			return stubbornProcess{p}, nil
		}
		info := f.open(t)

		f.Close(info.ID)
		time.Sleep(killAfter)
		synctest.Wait()
		hungUp, killed := p.signals()
		assert.True(t, hungUp)
		assert.True(t, killed)
	})
}

func TestShutdownEndsEveryTerminalAndRefusesNewOnes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeHost(t, Config{})
		f.open(t)
		f.open(t)
		require.NoError(t, f.Shutdown(t.Context()))
		for i := range 2 {
			hungUp, _ := f.proc(i).signals()
			assert.True(t, hungUp)
		}
		assert.Empty(t, f.List())
		_, err := f.Open(t.Context(), OpenRequest{Command: "claude", Cwd: t.TempDir()})
		assert.ErrorIs(t, err, ErrShuttingDown)
	})
}

func TestShutdownWithoutTerminalsSucceedsAfterTheDeadline(t *testing.T) {
	f := newFakeHost(t, Config{})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.NoError(t, f.Shutdown(ctx))
	_, err := f.Open(t.Context(), OpenRequest{Command: "claude", Cwd: t.TempDir()})
	assert.ErrorIs(t, err, ErrShuttingDown)
}

func TestOpenRefusedWhileTheServerDrains(t *testing.T) {
	f := newFakeHost(t, Config{BeginWork: func() (func(), bool) { return func() {}, false }})
	_, err := f.Open(t.Context(), OpenRequest{Command: "claude", Cwd: t.TempDir()})
	require.ErrorIs(t, err, ErrShuttingDown)
	assert.Empty(t, f.spawned)
}

func TestTerminalByTTYFindsRunningTerminalsOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeHost(t, Config{})
		a := f.open(t)
		b := f.open(t)
		id, ok := f.TerminalByTTY("/dev/ttys001")
		assert.True(t, ok)
		assert.Equal(t, b.ID, id)
		f.proc(0).exitWith(0)
		synctest.Wait()
		_, ok = f.TerminalByTTY(a.TTY)
		assert.False(t, ok, "an ended terminal's tty may be someone else's now")
		_, ok = f.TerminalByTTY("")
		assert.False(t, ok)
		assert.NotEqual(t, a.ID, b.ID)
	})
}

func TestASlowClientIsDropped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeHost(t, Config{})
		info := f.open(t)
		p := f.proc(0)
		a, err := f.Attach(info.ID, 0)
		require.NoError(t, err)
		for range subscriberBuffer + 1 {
			p.emit("x")
			time.Sleep(DefaultFlushInterval)
			synctest.Wait()
		}
		events := received(a.Events)
		assert.Len(t, events, subscriberBuffer)
		_, open := <-a.Events
		assert.False(t, open, "closed without EventClosed: the client attaches again from its offset")
		a.Detach()
	})
}

func TestOpenDoesNotHoldTheHostWhileTheShellStarts(t *testing.T) {
	f := newFakeHost(t, Config{})
	running := f.open(t)
	starting := make(chan struct{})
	release := make(chan struct{})
	f.start = func(context.Context, []string, string, []string, int, int) (process, error) {
		close(starting)
		<-release
		return newFakeProcess(9), nil
	}
	opened := make(chan error, 1)
	go func() {
		_, err := f.Open(context.WithoutCancel(t.Context()), OpenRequest{Command: "claude", Cwd: t.TempDir()})
		opened <- err
	}()
	<-starting

	listed := make(chan []Info, 1)
	go func() { listed <- f.List() }()
	select {
	case infos := <-listed:
		require.Len(t, infos, 1)
		assert.Equal(t, running.ID, infos[0].ID)
	case <-time.After(10 * time.Second): //nolint:kennlint // deadlinetest: the select shows List does not wait for the start
		require.FailNow(t, "List waited for a shell to start")
	}
	close(release)
	require.NoError(t, <-opened)
	assert.Len(t, f.List(), 2)
}

func TestShutdownWhileAShellStartsEndsIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeHost(t, Config{})
		p := newFakeProcess(0)
		starting := make(chan struct{})
		release := make(chan struct{})
		f.start = func(context.Context, []string, string, []string, int, int) (process, error) {
			close(starting)
			<-release
			return p, nil
		}
		opened := make(chan error, 1)
		go func() {
			_, err := f.Open(t.Context(), OpenRequest{Command: "claude", Cwd: t.TempDir()})
			opened <- err
		}()
		<-starting
		shut := make(chan error, 1)
		go func() { shut <- f.Shutdown(t.Context()) }()
		synctest.Wait()
		select {
		case <-shut:
			require.FailNow(t, "Shutdown returned while a shell was starting")
		default:
		}

		close(release)
		require.ErrorIs(t, <-opened, ErrShuttingDown)
		require.NoError(t, <-shut)
		hungUp, _ := p.signals()
		assert.True(t, hungUp, "the shell that started too late is ended")
		assert.Empty(t, f.List())
	})
}

func TestACloseReachesAClientThatIsBehind(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeHost(t, Config{})
		info := f.open(t)
		p := f.proc(0)
		a, err := f.Attach(info.ID, 0)
		require.NoError(t, err)
		defer a.Detach()
		for range subscriberBuffer {
			p.emit("x")
			time.Sleep(DefaultFlushInterval)
			synctest.Wait()
		}

		require.True(t, f.Close(info.ID))
		events := received(a.Events)
		assert.Len(t, events, subscriberBuffer, "no room for EventClosed")
		select {
		case <-a.Closed:
		default:
			assert.Fail(t, "Closed tells the close from falling behind")
		}
	})
}

func TestAClientThatFellBehindIsNotTold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeHost(t, Config{})
		info := f.open(t)
		p := f.proc(0)
		a, err := f.Attach(info.ID, 0)
		require.NoError(t, err)
		defer a.Detach()
		for range subscriberBuffer + 1 {
			p.emit("x")
			time.Sleep(DefaultFlushInterval)
			synctest.Wait()
		}
		assert.Len(t, received(a.Events), subscriberBuffer)
		select {
		case <-a.Closed:
			assert.Fail(t, "the terminal still runs")
		default:
		}
	})
}

func TestShutdownKillsNoTerminalWhoseShellWasReaped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeHost(t, Config{})
		reaped, stuck := newFakeProcess(0), newFakeProcess(1)
		procs := []process{stubbornProcess{reaped}, stubbornProcess{stuck}}
		f.start = func(context.Context, []string, string, []string, int, int) (process, error) {
			p := procs[0]
			procs = procs[1:]
			return p, nil
		}
		f.open(t)
		f.open(t)
		reaped.exit <- 0
		synctest.Wait()

		ctx, cancel := context.WithTimeout(t.Context(), drainGrace/2)
		defer cancel()
		require.ErrorIs(t, f.Shutdown(ctx), context.DeadlineExceeded)
		_, killed := reaped.signals()
		assert.False(t, killed, "its process group ID may be another's by now")
		_, killed = stuck.signals()
		assert.True(t, killed)
		// Let the reaped one's output drain, so its goroutines end.
		time.Sleep(drainGrace)
		synctest.Wait()
	})
}

func TestEndedReportsTerminalsThatEndBeforeShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		var ended []string
		f := newFakeHost(t, Config{Ended: func(id string) {
			mu.Lock()
			defer mu.Unlock()
			ended = append(ended, id)
		}})
		exits, closed, atShutdown := f.open(t), f.open(t), f.open(t)
		f.proc(0).exitWith(0)
		synctest.Wait()
		require.True(t, f.Close(closed.ID))
		synctest.Wait()
		require.NoError(t, f.Shutdown(t.Context()))
		synctest.Wait()

		mu.Lock()
		defer mu.Unlock()
		assert.Equal(t, []string{exits.ID, closed.ID}, ended, "not %s: it is to be resumed", atShutdown.ID)
	})
}
