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

// ProcessChecker tells whether a process runs claude right now.
type ProcessChecker interface {
	IsClaude(ctx context.Context, pid int) (bool, error)
}

// psChecker asks ps for the process's command.
type psChecker struct{ run live.Runner }

func (c psChecker) IsClaude(ctx context.Context, pid int) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	out, err := c.run(ctx, "ps", "-o", "comm=", "-p", strconv.Itoa(pid))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return false, ctxErr
		}
		// ps exits 1 when no such process runs.
		return false, nil
	}
	comm := strings.TrimSpace(string(out))
	if i := strings.LastIndex(comm, "/"); i >= 0 {
		comm = comm[i+1:]
	}
	return comm == "claude", nil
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

// end sends SIGTERM to pid and, when it still runs claude after the grace
// period, SIGKILL. It refuses with ErrNotClaude, signalling nothing, when
// pid is not a claude process; each signal goes only to a process that was
// claude just before.
func (e *processEnder) end(ctx context.Context, pid int) error {
	if pid <= 0 {
		return ErrNotClaude
	}
	claude, err := e.procs.IsClaude(ctx, pid)
	if err != nil {
		return err
	}
	if !claude {
		return ErrNotClaude
	}
	if err := e.signal.Signal(pid, SignalTerm); err != nil {
		if processGone(err) {
			return nil
		}
		return fmt.Errorf("lifecycle: end process: %w", err)
	}
	gone, err := e.waitGone(ctx, pid, termGrace)
	if err != nil || gone {
		return err
	}
	if err := e.signal.Signal(pid, SignalKill); err != nil {
		if processGone(err) {
			return nil
		}
		return fmt.Errorf("lifecycle: kill process: %w", err)
	}
	_, err = e.waitGone(ctx, pid, killWait)
	return err
}

// waitGone polls until pid no longer runs claude, for at most limit.
func (e *processEnder) waitGone(ctx context.Context, pid int, limit time.Duration) (bool, error) {
	for waited := time.Duration(0); waited < limit; waited += exitPoll {
		if err := e.sleep(ctx, exitPoll); err != nil {
			return false, err
		}
		claude, err := e.procs.IsClaude(ctx, pid)
		if err != nil {
			return false, err
		}
		if !claude {
			return true, nil
		}
	}
	return false, nil
}
