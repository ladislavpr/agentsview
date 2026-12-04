package lifecycle

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/live"
)

func TestProcessEnderEnd(t *testing.T) {
	// claude for the check before SIGTERM and the 30 of the grace period,
	// then gone after SIGKILL.
	killed := append(slices.Repeat([]bool{true}, 31), false)
	for _, tt := range []struct {
		name       string
		claude     []bool
		starts     []string
		signalErr  map[Signal]error
		wantErr    error
		wantSignal []Signal
		wantChecks int
	}{
		{"not claude: nothing is signalled", []bool{false}, nil, nil, ErrNotClaude, nil, 1},
		{"exits after SIGTERM", []bool{true, true, false}, nil, nil, nil, []Signal{SignalTerm}, 3},
		{"ignores SIGTERM: killed", killed, nil, nil, nil, []Signal{SignalTerm, SignalKill}, 32},
		// 1 check before, 30 during the grace period, 10 after SIGKILL.
		{"survives SIGKILL", []bool{true}, nil, nil, ErrStillRunning, []Signal{SignalTerm, SignalKill}, 41},
		{"its ID taken by another claude: not killed", []bool{true}, []string{"t0", "t0", "t1"}, nil, nil, []Signal{SignalTerm}, 3},
		{"gone before SIGTERM", []bool{true}, nil, map[Signal]error{SignalTerm: os.ErrProcessDone}, nil, []Signal{SignalTerm}, 1},
		{"gone before SIGKILL", []bool{true}, nil, map[Signal]error{SignalKill: syscall.ESRCH}, nil, []Signal{SignalTerm, SignalKill}, 31},
	} {
		t.Run(tt.name, func(t *testing.T) {
			checker := &scriptedChecker{answers: tt.claude, starts: tt.starts}
			signaller := &recordingSignaller{err: tt.signalErr}
			e := newProcessEnder(checker, signaller)
			var slept time.Duration
			e.sleep = func(_ context.Context, d time.Duration) error { slept += d; return nil }

			err := e.end(t.Context(), 4242)

			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.wantSignal, signaller.sent)
			assert.Equal(t, tt.wantChecks, checker.asked)
			assert.LessOrEqual(t, slept, termGrace+killWait)
		})
	}
}

func TestProcessEnderReportsPermissionError(t *testing.T) {
	signaller := &recordingSignaller{err: map[Signal]error{SignalTerm: syscall.EPERM}}
	e := newProcessEnder(&scriptedChecker{answers: []bool{true}}, signaller)

	err := e.end(t.Context(), 4242)

	require.ErrorIs(t, err, syscall.EPERM)
	assert.Equal(t, []Signal{SignalTerm}, signaller.sent)
}

func TestProcessEnderRefusesInvalidPID(t *testing.T) {
	checker := &scriptedChecker{answers: []bool{true}}
	err := newProcessEnder(checker, &recordingSignaller{}).end(t.Context(), 0)
	require.ErrorIs(t, err, ErrNotClaude)
	assert.Zero(t, checker.asked)
}

func TestPSChecker(t *testing.T) {
	for _, tt := range []struct {
		name string
		out  string
		err  error
		want Process
	}{
		{"claude", "Thu Dec  4 10:00:00 2026     claude\n", nil, Process{Claude: true, Start: "Thu Dec 4 10:00:00 2026"}},
		{"claude by path", "Thu Dec  4 10:00:00 2026     /Users/x/my tools/claude\n", nil, Process{Claude: true, Start: "Thu Dec 4 10:00:00 2026"}},
		{"another program", "Fri Dec  5 09:00:00 2026     node\n", nil, Process{Start: "Fri Dec 5 09:00:00 2026"}},
		{"Claude desktop app", "Thu Dec  4 10:00:00 2026     Claude\n", nil, Process{Start: "Thu Dec 4 10:00:00 2026"}},
		{"no such process", "", exitStatus(1), Process{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var args []string
			c := psChecker{run: func(_ context.Context, name string, a ...string) ([]byte, error) {
				args = append([]string{name}, a...)
				return []byte(tt.out), tt.err
			}}
			got, err := c.Identify(t.Context(), 4242)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, []string{"ps", "-o", "lstart=", "-o", "comm=", "-p", "4242"}, args)
		})
	}
}

// An iTerm tab: iTermServer 920 (no tty) -> login 939 -> zsh 969 ->
// claude 1000.
var itermTab = map[int]int{939: 920, 969: 939, 1000: 969}

func TestAncestorsOnTTY(t *testing.T) {
	assert.Equal(t, []int{969, 939}, ancestorsOnTTY(1000, itermTab))
	assert.Empty(t, ancestorsOnTTY(1000, map[int]int{1000: 5}), "a claude the tab runs directly")
	assert.Empty(t, ancestorsOnTTY(1000, map[int]int{}), "claude not on the tty")
	assert.Equal(t, []int{2, 3}, ancestorsOnTTY(1, map[int]int{1: 2, 2: 3, 3: 2}), "a cycle ends")
}

func TestMayCloseTerminal(t *testing.T) {
	ancestors := []int{969, 939}
	for _, tt := range []struct {
		name      string
		left      map[int]int
		ancestors []int
		want      bool
	}{
		// A prompt's helper daemon, re-parented to launchd, and an MCP
		// server claude left behind.
		{"only the shell is left", map[int]int{939: 920, 969: 939, 11216: 1, 11222: 11216, 66986: 1}, ancestors, true},
		{"the shell runs another job", map[int]int{939: 920, 969: 939, 2000: 969}, ancestors, false},
		{"the shell is gone: the tty may be a new tab's", map[int]int{3000: 2990}, ancestors, false},
		{"nothing is left", map[int]int{}, ancestors, false},
		{"no ancestors", map[int]int{3000: 2990}, nil, false},
		{"ps could not tell", nil, ancestors, false},
		{"a wrapper that ended with claude", map[int]int{939: 920, 969: 939}, []int{980, 969, 939}, true},
	} {
		assert.Equal(t, tt.want, mayCloseTerminal(tt.left, tt.ancestors), tt.name)
	}
}

func TestMayCloseBuiltin(t *testing.T) {
	assert.True(t, mayCloseBuiltin(map[int]int{}, nil), "the terminal's command was claude itself")
	assert.True(t, mayCloseBuiltin(map[int]int{969: 900}, []int{969}))
	assert.False(t, mayCloseBuiltin(map[int]int{969: 900, 2000: 969}, []int{969}), "another job in the shell")
	assert.False(t, mayCloseBuiltin(nil, []int{969}), "ps could not tell")
}

// psTab answers ps for a claude process 1000 on ttys007: its tty, then
// what runs on the tty before and after it ended.
func psTab(tty string, before, after string) *recorder {
	calls := 0
	return &recorder{handle: func(name string, args []string) ([]byte, error) {
		if name != "ps" {
			return nil, &exec.ExitError{}
		}
		switch args[0] {
		case "-o":
			return []byte(tty + "\n"), nil
		case "-t":
			calls++
			if calls == 1 {
				return []byte(before), nil
			}
			if after == "" {
				// ps says so when the tty is gone.
				return nil, exitStatus(1)
			}
			return []byte(after), nil
		}
		return nil, &exec.ExitError{}
	}}
}

func runningSession(app string) live.Session {
	return live.Session{ID: "s1", PID: 1000, Status: live.StatusIdle, Terminal: live.Terminal{App: app}}
}

func TestClose(t *testing.T) {
	for _, tt := range []struct {
		name       string
		app        string
		tty        string
		before     string
		after      string
		want       string
		wantTarget *TerminalTarget
	}{
		{
			name:   "closes the tab once only its shell is left",
			app:    "iterm",
			tty:    "ttys007",
			before: "939 920\n969 939\n1000 969\n",
			after:  "939 920\n969 939\n",
			want:   TerminalClosed,
			wantTarget: &TerminalTarget{
				Session: runningSession("iterm"), TTY: "/dev/ttys007", ShellPID: 969,
			},
		},
		{
			name:   "keeps a tab whose shell runs another job",
			app:    "iterm",
			tty:    "ttys007",
			before: "939 920\n969 939\n1000 969\n2000 969\n",
			after:  "939 920\n969 939\n2000 969\n",
			want:   TerminalLeftOpen,
		},
		{
			name:   "keeps a tab that closed itself",
			app:    "terminal-app",
			tty:    "ttys007",
			before: "939 920\n969 939\n1000 969\n",
			after:  "",
			want:   TerminalLeftOpen,
		},
		{
			name: "no tab for a session without a tty",
			app:  "unknown",
			tty:  "??",
			want: TerminalNone,
		},
		{
			name:   "closes a built-in terminal whose command was claude",
			app:    live.TerminalAppBuiltin,
			tty:    "ttys009",
			before: "1000 77\n",
			after:  "",
			want:   TerminalClosed,
			wantTarget: &TerminalTarget{
				Session: runningSession(live.TerminalAppBuiltin), TTY: "/dev/ttys009",
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec := psTab(tt.tty, tt.before, tt.after)
			closer := &fakeCloser{}
			signaller := &recordingSignaller{}
			sess := runningSession(tt.app)
			svc := newTestService(t, Config{
				Sessions: &fakeSessions{sessions: []live.Session{sess}},
				Closer:   closer,
				Signal:   signaller,
			}, rec)

			result, err := svc.Close(t.Context(), "s1")
			require.NoError(t, err)

			assert.Equal(t, CloseResult{Terminal: tt.want}, result)
			assert.Equal(t, []Signal{SignalTerm}, signaller.sent)
			if tt.wantTarget == nil {
				assert.Empty(t, closer.targets)
			} else {
				assert.Equal(t, []TerminalTarget{*tt.wantTarget}, closer.targets)
			}
		})
	}
}

func TestCloseRefusals(t *testing.T) {
	finished := runningSession("iterm")
	finished.ID, finished.Status = "done", live.StatusFinished
	for _, tt := range []struct {
		name    string
		id      string
		claude  bool
		wantErr error
	}{
		{"unknown session", "nope", true, ErrNotFound},
		{"finished session", "done", true, ErrEnded},
		{"pid no longer claude", "s1", false, ErrEnded},
	} {
		t.Run(tt.name, func(t *testing.T) {
			closer := &fakeCloser{}
			signaller := &recordingSignaller{}
			svc := newTestService(t, Config{
				Sessions:  &fakeSessions{sessions: []live.Session{runningSession("iterm"), finished}},
				Closer:    closer,
				Signal:    signaller,
				Processes: &scriptedChecker{answers: []bool{tt.claude}},
			}, psTab("ttys007", "969 939\n1000 969\n", "969 939\n"))

			_, err := svc.Close(t.Context(), tt.id)
			require.ErrorIs(t, err, tt.wantErr)
			assert.Empty(t, signaller.sent)
			assert.Empty(t, closer.targets)

			err = svc.Kill(t.Context(), tt.id)
			require.ErrorIs(t, err, tt.wantErr)
			assert.Empty(t, signaller.sent)
		})
	}
}

func TestKillLeavesTheTab(t *testing.T) {
	rec := psTab("ttys007", "969 939\n1000 969\n", "969 939\n")
	closer := &fakeCloser{}
	signaller := &recordingSignaller{}
	svc := newTestService(t, Config{
		Sessions: &fakeSessions{sessions: []live.Session{runningSession("iterm")}},
		Closer:   closer,
		Signal:   signaller,
	}, rec)

	require.NoError(t, svc.Kill(t.Context(), "s1"))

	assert.Equal(t, []Signal{SignalTerm}, signaller.sent)
	assert.Empty(t, closer.targets)
	assert.Empty(t, rec.called("ps"), "the default checker is replaced; no tab lookup")
}

func TestCloseWithoutCloserEndsTheSession(t *testing.T) {
	signaller := &recordingSignaller{}
	svc := newTestService(t, Config{
		Sessions: &fakeSessions{sessions: []live.Session{runningSession("iterm")}},
		Signal:   signaller,
	}, psTab("ttys007", "969 939\n1000 969\n", "969 939\n"))

	result, err := svc.Close(t.Context(), "s1")
	require.NoError(t, err)
	assert.Equal(t, CloseResult{Terminal: TerminalNone}, result)
	assert.Equal(t, []Signal{SignalTerm}, signaller.sent)
}

func TestCloseKeepsBuiltinTerminalWhenPSFails(t *testing.T) {
	for name, failure := range map[string]error{
		"ps fails otherwise":         exitStatus(2),
		"ps exits 1 printing output": exitStatus(1),
		"ps does not run":            exec.ErrNotFound,
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			rec := &recorder{handle: func(name string, args []string) ([]byte, error) {
				switch {
				case name == "ps" && args[0] == "-o":
					return []byte("ttys009\n"), nil
				case name == "ps" && args[0] == "-t":
					calls++
					if calls == 1 {
						return []byte("1000 77\n"), nil
					}
					if failure == exitStatus(1) {
						return []byte("1000 77\n"), failure
					}
					return nil, failure
				}
				return nil, exitStatus(1)
			}}
			closer := &fakeCloser{}
			svc := newTestService(t, Config{
				Sessions: &fakeSessions{sessions: []live.Session{runningSession(live.TerminalAppBuiltin)}},
				Closer:   closer,
			}, rec)

			result, err := svc.Close(t.Context(), "s1")
			require.NoError(t, err)

			assert.Equal(t, CloseResult{Terminal: TerminalLeftOpen}, result)
			assert.Empty(t, closer.targets)
		})
	}
}
