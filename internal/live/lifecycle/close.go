package lifecycle

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.kenn.io/agentsview/internal/live"
)

// TerminalTarget is the tab (or tmux pane) of a session whose claude
// process has ended.
type TerminalTarget struct {
	// Session is the session as the live snapshot showed it: its
	// terminal app, built-in terminal ID and tmux pane.
	Session live.Session
	// TTY is the claude process's own tty: the tab's, or the tmux
	// pane's in tmux.
	TTY string
	// ShellPID is a process of the tab that is still there (claude's
	// shell), for terminals that find a window by a process in it
	// (kitty); 0 when none is left, as in a built-in terminal whose
	// command was claude itself.
	ShellPID int
}

// TerminalCloser closes the tab of an ended session: in tmux its pane
// (tmux kill-pane), in a built-in terminal that terminal, else the
// terminal app's tab. It reports whether it closed one. The wiring phase
// implements it on top of the terminal controller and the pty host.
type TerminalCloser interface {
	CloseTerminal(ctx context.Context, t TerminalTarget) (bool, error)
}

// Terminal outcomes of Close and Cleanup.
const (
	// TerminalNone: the session had no tab of its own (no tty, such as
	// an editor's extension), or no closer is configured.
	TerminalNone = "none"
	// TerminalClosed: its tab was closed.
	TerminalClosed = "closed"
	// TerminalLeftOpen: its tab stays, because something else runs in
	// it or it could not be closed.
	TerminalLeftOpen = "left_open"
)

// CloseResult tells what Close did besides ending the process.
type CloseResult struct {
	Terminal string `json:"terminal" enum:"none,closed,left_open"`
}

// located is where a running session shows: its tty and the ancestors of
// its claude process on that tty, nearest first (its shell, login, a
// wrapper such as caffeinate).
type located struct {
	tty       string
	ancestors []int
}

// Kill ends the session's claude process (SIGTERM, then SIGKILL) and
// leaves its tab.
func (s *Service) Kill(ctx context.Context, id string) error {
	sess, err := s.lookup(ctx, id)
	if err != nil {
		return err
	}
	if sess.Status == live.StatusFinished {
		return ErrEnded
	}
	return s.endProcess(ctx, sess.PID)
}

// Close ends the session's claude process, then closes its tab (in tmux,
// its pane) unless something else runs there. The worktree and branch
// stay; Cleanup removes them.
func (s *Service) Close(ctx context.Context, id string) (CloseResult, error) {
	sess, err := s.lookup(ctx, id)
	if err != nil {
		return CloseResult{}, err
	}
	if sess.Status == live.StatusFinished {
		return CloseResult{}, ErrEnded
	}
	return s.closeSession(ctx, sess)
}

// closeSession ends a running session and closes its tab.
func (s *Service) closeSession(ctx context.Context, sess live.Session) (CloseResult, error) {
	// Found while claude runs: afterwards its tty may already be another
	// tab's. Ending the session does not depend on finding it.
	loc := s.locate(ctx, sess.PID)
	// Ended first, so the terminal does not ask whether to close a tab
	// with a running process.
	if err := s.endProcess(ctx, sess.PID); err != nil {
		return CloseResult{}, err
	}
	if loc == nil || s.closer == nil {
		return CloseResult{Terminal: TerminalNone}, nil
	}
	if s.closeTerminal(ctx, sess, *loc) {
		return CloseResult{Terminal: TerminalClosed}, nil
	}
	return CloseResult{Terminal: TerminalLeftOpen}, nil
}

// endProcess ends a session's process. A pid that no longer runs claude
// is a session that has ended.
func (s *Service) endProcess(ctx context.Context, pid int) error {
	err := s.ender.end(ctx, pid)
	if errors.Is(err, ErrNotClaude) {
		return ErrEnded
	}
	return err
}

// locate finds the tty of a running claude process and its ancestors on
// that tty; nil when it has no tty or ps cannot tell.
func (s *Service) locate(ctx context.Context, pid int) *located {
	out, err := s.output(ctx, commandTimeout, "ps", "-o", "tty=", "-p", strconv.Itoa(pid))
	if err != nil {
		return nil
	}
	tty := normalizeTTY(string(out))
	if tty == "" {
		return nil
	}
	onTTY := s.processesOnTTY(ctx, tty)
	if onTTY == nil {
		return nil
	}
	return &located{tty: tty, ancestors: ancestorsOnTTY(pid, onTTY)}
}

// closeTerminal closes the tab of an ended session when mayCloseTerminal
// allows it.
func (s *Service) closeTerminal(ctx context.Context, sess live.Session, loc located) bool {
	left := s.processesOnTTY(ctx, loc.tty)
	builtin := sess.Terminal.App == live.TerminalAppBuiltin
	if builtin && !mayCloseBuiltin(left, loc.ancestors) || !builtin && !mayCloseTerminal(left, loc.ancestors) {
		return false
	}
	target := TerminalTarget{Session: sess, TTY: loc.tty}
	for _, p := range loc.ancestors {
		if _, ok := left[p]; ok {
			target.ShellPID = p
			break
		}
	}
	closed, err := s.closer.CloseTerminal(ctx, target)
	return err == nil && closed
}

var pidPair = regexp.MustCompile(`^(\d+)\s+(\d+)$`)

// processesOnTTY maps each process on tty to its parent; nil when ps
// could not tell. ps exits 1, printing nothing, when the tty is gone:
// that is an empty map. Any other failure (a timeout, a ps that could not
// run) is nil, so no tab is closed on a guess.
func (s *Service) processesOnTTY(ctx context.Context, tty string) map[int]int {
	out, err := s.output(ctx, commandTimeout, "ps", "-t", strings.TrimPrefix(tty, "/dev/"), "-o", "pid=,ppid=")
	if err != nil {
		exit, ok := errors.AsType[exitCoder](err)
		if !ok || exit.ExitCode() != 1 || strings.TrimSpace(string(out)) != "" {
			return nil
		}
	}
	procs := map[int]int{}
	for line := range strings.SplitSeq(string(out), "\n") {
		m := pidPair.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		pid, err1 := strconv.Atoi(m[1])
		ppid, err2 := strconv.Atoi(m[2])
		if err1 == nil && err2 == nil {
			procs[pid] = ppid
		}
	}
	return procs
}

// ancestorsOnTTY climbs from pid through its parents while they run on the
// same tty (onTTY maps those processes to their parents), nearest first.
func ancestorsOnTTY(pid int, onTTY map[int]int) []int {
	var ancestors []int
	p, ok := onTTY[pid]
	for ok && p > 1 && !slices.Contains(ancestors, p) {
		if _, on := onTTY[p]; !on {
			break
		}
		ancestors = append(ancestors, p)
		p, ok = onTTY[p]
	}
	return ancestors
}

// mayCloseTerminal reports whether a terminal app's tab may be closed,
// given what runs on its tty (pid to parent) after claude ended:
//   - one of claude's ancestors must still be there; otherwise the tab
//     closed itself, and its tty may already be a new tab's;
//   - none of them may have another child (a suspended claude, a dev
//     server started with &): closing would kill it. Processes that left
//     the shell (a prompt's helper daemon, now under launchd) do not
//     count.
func mayCloseTerminal(left map[int]int, ancestors []int) bool {
	if left == nil {
		return false
	}
	present := false
	for _, p := range ancestors {
		if _, ok := left[p]; ok {
			present = true
			break
		}
	}
	return present && noOtherJob(left, ancestors)
}

// mayCloseBuiltin is mayCloseTerminal for the app's own terminals, which
// are found by their ID rather than their tty, so a tty taken by a new tab
// is no risk: one whose shell is gone may be closed too.
func mayCloseBuiltin(left map[int]int, ancestors []int) bool {
	return left != nil && noOtherJob(left, ancestors)
}

// noOtherJob reports whether every process left whose parent is one of
// the ancestors is an ancestor itself.
func noOtherJob(left map[int]int, ancestors []int) bool {
	for pid, ppid := range left {
		if slices.Contains(ancestors, ppid) && !slices.Contains(ancestors, pid) {
			return false
		}
	}
	return true
}

// normalizeTTY turns a ps tty into a device path; "?" and "??" (no
// terminal) become empty.
func normalizeTTY(tty string) string {
	tty = strings.TrimSpace(tty)
	if tty == "" || tty == "?" || tty == "??" {
		return ""
	}
	if strings.HasPrefix(tty, "/dev/") {
		return tty
	}
	return "/dev/" + tty
}

// exitCoder is an error that tells a command's exit status, as
// *exec.ExitError does.
type exitCoder interface {
	error
	ExitCode() int
}
