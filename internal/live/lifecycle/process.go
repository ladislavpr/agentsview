package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"go.kenn.io/agentsview/internal/live"
)

const (
	// termGrace is how long a claude process gets to exit after SIGTERM
	// before it is killed.
	termGrace = 3 * time.Second
	// killWait is how long to wait for a killed process to go, so its
	// tab is closed after it.
	killWait = time.Second
	// exitPoll is how often an ending process is checked.
	exitPoll = 100 * time.Millisecond
)

// Signal is a signal this package sends.
type Signal int

const (
	// SignalTerm asks a process to exit (SIGTERM).
	SignalTerm Signal = iota + 1
	// SignalKill ends it (SIGKILL).
	SignalKill
)

// Signaller sends signals to processes. A process that is already gone
// reports os.ErrProcessDone or syscall.ESRCH.
type Signaller interface {
	Signal(pid int, sig Signal) error
}

// ErrStillRunning reports a claude process that SIGKILL did not end in
// time.
var ErrStillRunning = errors.New("the claude process did not end")

// Process is what ps says about a process ID now.
type Process struct {
	// Claude reports that it runs claude.
	Claude bool
	// Start is its start time as ps prints it; another process that gets
	// the same ID later has another. Empty when no process has the ID.
	Start string
}

// ProcessChecker tells what runs as a process ID right now.
type ProcessChecker interface {
	Identify(ctx context.Context, pid int) (Process, error)
}

// psChecker asks ps for the process's start time and command.
type psChecker struct{ run live.Runner }

func (c psChecker) Identify(ctx context.Context, pid int) (Process, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	out, err := c.run(ctx, "ps", "-o", "lstart=", "-o", "comm=", "-p", strconv.Itoa(pid))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Process{}, ctxErr
		}
		// ps exits 1 when no such process runs.
		return Process{}, nil
	}
	// lstart is five words, such as "Thu Dec  4 10:00:00 2026"; the
	// command (a path, maybe with spaces) follows.
	fields := strings.Fields(string(out))
	if len(fields) < 6 {
		return Process{}, nil
	}
	comm := strings.Join(fields[5:], " ")
	if i := strings.LastIndex(comm, "/"); i >= 0 {
		comm = comm[i+1:]
	}
	return Process{Claude: comm == "claude", Start: strings.Join(fields[:5], " ")}, nil
}

// osSignaller signals real processes.
type osSignaller struct{}

func (osSignaller) Signal(pid int, sig Signal) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	if sig == SignalKill {
		return p.Kill()
	}
	return p.Signal(syscall.SIGTERM)
}

func processGone(err error) bool {
	return errors.Is(err, os.ErrProcessDone) || errors.Is(err, syscall.ESRCH)
}

// processEnder ends claude processes and only those.
type processEnder struct {
	procs  ProcessChecker
	signal Signaller
	sleep  func(ctx context.Context, d time.Duration) error
}

func newProcessEnder(procs ProcessChecker, signal Signaller) *processEnder {
	return &processEnder{procs: procs, signal: signal, sleep: sleepContext}
}

// end sends SIGTERM to pid and, when the same claude process still runs
// after the grace period, SIGKILL. It refuses with ErrNotClaude, signalling
// nothing, when pid is not a claude process. The process is told apart by
// its start time: each signal goes only to the process found first, as
// checked just before, never to one that got its ID since. Only the
// process is signalled, not its process group, which in a terminal may be
// the shell's. When SIGKILL did not end it in time, end reports
// ErrStillRunning.
func (e *processEnder) end(ctx context.Context, pid int) error {
	if pid <= 0 {
		return ErrNotClaude
	}
	p, err := e.procs.Identify(ctx, pid)
	if err != nil {
		return err
	}
	if !p.Claude {
		return ErrNotClaude
	}
	if err := e.signal.Signal(pid, SignalTerm); err != nil {
		if processGone(err) {
			return nil
		}
		return fmt.Errorf("lifecycle: end process: %w", err)
	}
	gone, err := e.waitGone(ctx, pid, p.Start, termGrace)
	if err != nil || gone {
		return err
	}
	// waitGone's last check found the same process an instant ago.
	if err := e.signal.Signal(pid, SignalKill); err != nil {
		if processGone(err) {
			return nil
		}
		return fmt.Errorf("lifecycle: kill process: %w", err)
	}
	gone, err = e.waitGone(ctx, pid, p.Start, killWait)
	if err != nil {
		return err
	}
	if !gone {
		return ErrStillRunning
	}
	return nil
}

// waitGone polls until pid is no longer the claude process that started
// at start, for at most limit.
func (e *processEnder) waitGone(ctx context.Context, pid int, start string, limit time.Duration) (bool, error) {
	for waited := time.Duration(0); waited < limit; waited += exitPoll {
		if err := e.sleep(ctx, exitPoll); err != nil {
			return false, err
		}
		p, err := e.procs.Identify(ctx, pid)
		if err != nil {
			return false, err
		}
		if !p.Claude || p.Start != start {
			return true, nil
		}
	}
	return false, nil
}
