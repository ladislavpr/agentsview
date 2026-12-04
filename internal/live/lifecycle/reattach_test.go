package lifecycle

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/live"
)

func TestReattach(t *testing.T) {
	cwd := tempRoot(t)
	home := tempRoot(t)
	detached := func(name, dir string) live.Session {
		return live.Session{
			ID: "s1", PID: 1000, Cwd: dir, Status: live.StatusIdle, Orphaned: true,
			Terminal: live.Terminal{App: "unknown", Tmux: &live.TmuxPane{Session: name}},
		}
	}
	for _, tt := range []struct {
		name     string
		session  live.Session
		terminal string
		app      string
		want     *LaunchPlan
		wantErr  error
	}{
		{
			name: "attaches in the session's folder", session: detached("work", cwd), terminal: TerminalBuiltin,
			want: &LaunchPlan{Terminal: TerminalBuiltin, Cwd: cwd, Argv: []string{"tmux", "attach-session", "-t", "=work"}, Title: "work"},
		},
		{
			name: "starts in home when the folder is gone", session: detached("my session", filepath.Join(cwd, "gone")), terminal: TerminalApp, app: "iterm",
			want: &LaunchPlan{Terminal: TerminalApp, App: "iterm", Cwd: home, Argv: []string{"tmux", "attach-session", "-t", "=my session"}, Title: "my session"},
		},
		{
			name: "a session a client shows", terminal: TerminalApp, wantErr: ErrNotDetached,
			session: func() live.Session { s := detached("work", cwd); s.Orphaned = false; return s }(),
		},
		{
			name: "a session outside tmux", terminal: TerminalApp, wantErr: ErrNotDetached,
			session: live.Session{ID: "s1", PID: 1000, Cwd: cwd, Status: live.StatusIdle, Orphaned: true},
		},
		{
			name: "a finished session", terminal: TerminalApp, wantErr: ErrEnded,
			session: func() live.Session { s := detached("work", cwd); s.Status = live.StatusFinished; return s }(),
		},
		{name: "a control character in the name", session: detached("w\x1b]0;x\x07", cwd), terminal: TerminalApp, wantErr: ErrInvalidTmuxName},
		{name: "an unknown terminal", session: detached("work", cwd), terminal: "xterm", wantErr: ErrInvalidTerminal},
		{name: "a built-in terminal with an app", session: detached("work", cwd), terminal: TerminalBuiltin, app: "iterm", wantErr: ErrInvalidTerminal},
	} {
		t.Run(tt.name, func(t *testing.T) {
			launcher := &fakeLauncher{id: "t9"}
			svc := newTestService(t, Config{
				Home:     home,
				Sessions: &fakeSessions{sessions: []live.Session{tt.session}},
				Launcher: launcher,
			}, &recorder{})

			launched, err := svc.Reattach(t.Context(), "s1", tt.terminal, tt.app)

			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				assert.Empty(t, launcher.plans)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, Launched{TerminalID: "t9"}, launched)
			assert.Equal(t, []LaunchPlan{*tt.want}, launcher.plans)
		})
	}
}
