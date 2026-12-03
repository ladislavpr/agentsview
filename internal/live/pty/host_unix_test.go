//go:build !windows

package pty

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// hangGuard bounds a wait for a real process event; it only fails a test
// that would otherwise hang.
const hangGuard = 10 * time.Second

// newRealHost runs real commands in /bin/sh with a scratch HOME, so no
// profile of the user's runs.
func newRealHost(t *testing.T) *Host {
	t.Helper()
	h := New(Config{
		Shell: "/bin/sh",
		Env: []string{
			"PATH=/usr/bin:/bin",
			"HOME=" + t.TempDir(),
			"AGENTSVIEW_AUTH_TOKEN=secret",
		},
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), hangGuard)
		defer cancel()
		assert.NoError(t, h.Shutdown(ctx))
	})
	return h
}

// collect reads an attachment until the command exits and returns its
// output and exit code.
func collect(t *testing.T, a *Attachment) (string, int) {
	t.Helper()
	var out strings.Builder
	out.Write(a.Replay)
	if a.Info.Exited {
		return out.String(), a.Info.ExitCode
	}
	timeout := time.After(hangGuard)
	for {
		select {
		case ev, ok := <-a.Events:
			require.True(t, ok, "the terminal ended without an exit")
			switch ev.Kind {
			case EventOutput:
				out.Write(ev.Output)
			case EventExit:
				return out.String(), ev.ExitCode
			case EventClosed:
				require.Fail(t, "the terminal closed without an exit")
			}
		case <-timeout:
			require.Fail(t, "no exit", "output so far: %q", out.String())
		}
	}
}

// waitFor reads output until it contains want.
func waitFor(t *testing.T, a *Attachment, want string) string {
	t.Helper()
	var out strings.Builder
	out.Write(a.Replay)
	timeout := time.After(hangGuard)
	for !strings.Contains(out.String(), want) {
		select {
		case ev, ok := <-a.Events:
			require.True(t, ok)
			out.Write(ev.Output)
		case <-timeout:
			require.Fail(t, "output never came", "want %q, got %q", want, out.String())
		}
	}
	return out.String()
}

func TestRealTerminalRunsTheCommandAndReportsItsExit(t *testing.T) {
	h := newRealHost(t)
	dir := t.TempDir()
	info, err := h.Open(t.Context(), OpenRequest{
		Command: `printf '%s|%s|%s|' "$TERM" "${AGENTSVIEW_AUTH_TOKEN-unset}" "$(pwd -P)"; test -t 0 && printf tty; exit 3`,
		Cwd:     dir,
	})
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(info.TTY, "/dev/"), info.TTY)
	a, err := h.Attach(info.ID, 0)
	require.NoError(t, err)
	defer a.Detach()

	out, code := collect(t, a)
	realDir, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	assert.Contains(t, out, "xterm-256color|unset|"+realDir+"|tty")
	assert.Equal(t, 3, code)

	got, ok := h.Get(info.ID)
	require.True(t, ok)
	assert.True(t, got.Exited)
	assert.Equal(t, int64(len(out)), got.End)
}

func TestRealTerminalTakesInputAndResizes(t *testing.T) {
	h := newRealHost(t)
	info, err := h.Open(t.Context(), OpenRequest{
		Command: `printf 'ready\n'; read line; stty size; printf 'got:%s\n' "$line"`,
		Cwd:     t.TempDir(),
	})
	require.NoError(t, err)
	a, err := h.Attach(info.ID, 0)
	require.NoError(t, err)
	defer a.Detach()

	waitFor(t, a, "ready")
	require.NoError(t, h.Resize(info.ID, 100, 40))
	require.NoError(t, h.Write(t.Context(), info.ID, []byte("hello\r")))
	out, code := collect(t, a)
	assert.Contains(t, out, "40 100")
	assert.Contains(t, out, "got:hello")
	assert.Equal(t, 0, code)
	assert.ErrorIs(t, h.Write(t.Context(), info.ID, []byte("x")), ErrEnded)
}

func TestRealTerminalIsFoundByItsTTY(t *testing.T) {
	h := newRealHost(t)
	info, err := h.Open(t.Context(), OpenRequest{Command: `printf 'ready\n'; read line`, Cwd: t.TempDir()})
	require.NoError(t, err)
	a, err := h.Attach(info.ID, 0)
	require.NoError(t, err)
	defer a.Detach()
	waitFor(t, a, "ready")

	id, ok := h.TerminalByTTY(info.TTY)
	assert.True(t, ok)
	assert.Equal(t, info.ID, id)
	// The pty is the session's terminal as ps reports it.
	_, err = os.Stat(info.TTY)
	assert.NoError(t, err)
}

func TestRealTerminalCloseEndsTheCommand(t *testing.T) {
	h := newRealHost(t)
	info, err := h.Open(t.Context(), OpenRequest{Command: `printf 'ready\n'; sleep 60`, Cwd: t.TempDir()})
	require.NoError(t, err)
	a, err := h.Attach(info.ID, 0)
	require.NoError(t, err)
	waitFor(t, a, "ready")

	require.True(t, h.Close(info.ID))
	ctx, cancel := context.WithTimeout(t.Context(), hangGuard)
	defer cancel()
	require.NoError(t, h.Shutdown(ctx), "the hung-up shell exited")
}
