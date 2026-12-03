package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// printKillGrace is how long a `claude -p` run that timed out gets after
// SIGTERM before it is killed.
const printKillGrace = 5 * time.Second

// nestingEnv are the variables Claude Code sets in its own sessions: a
// claude child that inherits them (the server started from a Claude Code
// terminal) refuses to start as a nested session.
var nestingEnv = []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT"}

// ExecPrintRunner runs the real claude CLI in print mode, from the
// temporary folder so no project CLAUDE.md applies.
type ExecPrintRunner struct {
	// Bin is the CLI; "claude" on PATH when empty.
	Bin string

	mu      sync.Mutex
	running map[int]bool
}

// RunPrint runs claude with args and input on its standard input. When
// ctx ends the run gets SIGTERM, then SIGKILL after printKillGrace.
func (r *ExecPrintRunner) RunPrint(ctx context.Context, args []string, input string) ([]byte, error) {
	bin := r.Bin
	if bin == "" {
		bin = "claude"
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = os.TempDir()
	cmd.Env = withoutNesting(os.Environ())
	cmd.Stdin = strings.NewReader(input)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = printKillGrace
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("claude -p: %w", err)
	}
	pid := cmd.Process.Pid
	r.track(pid, true)
	err := cmd.Wait()
	r.track(pid, false)
	if err == nil {
		return stdout.Bytes(), nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return stdout.Bytes(), fmt.Errorf("claude -p timed out: %w", ctxErr)
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		detail := clip(stderr.String(), 200)
		if detail == "" {
			detail = "no output"
		}
		return stdout.Bytes(), fmt.Errorf("claude -p exited with %d: %s", exit.ExitCode(), detail)
	}
	return stdout.Bytes(), fmt.Errorf("claude -p: %w", err)
}

// Running returns the process IDs of the runs going on now, so the live
// scan can leave them out of the sessions it lists.
func (r *ExecPrintRunner) Running() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	pids := make([]int, 0, len(r.running))
	for pid := range r.running {
		pids = append(pids, pid)
	}
	slices.Sort(pids)
	return pids
}

func (r *ExecPrintRunner) track(pid int, on bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running == nil {
		r.running = map[int]bool{}
	}
	if on {
		r.running[pid] = true
	} else {
		delete(r.running, pid)
	}
}

// withoutNesting drops Claude Code's nesting variables from env.
func withoutNesting(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(nestingEnv, name)
	})
}
