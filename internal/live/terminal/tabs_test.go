package terminal

import (
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/live/pty"
)

func TestOpenTabITerm(t *testing.T) {
	c, runner, _ := newTestController(t, nil)

	err := c.OpenTab(t.Context(), TabRequest{App: "iterm", Cwd: `/work/it's "here"`, Argv: []string{"claude"}})
	require.NoError(t, err)

	want := `tell application "iTerm"
  activate
  if (count of windows) is 0 then
    set newWindow to (create window with default profile)
    tell current session of newWindow
      write text "cd '/work/it'\\''s \"here\"' && claude"
    end tell
  else
    tell current window
      set newTab to (create tab with default profile)
      tell current session of newTab
        write text "cd '/work/it'\\''s \"here\"' && claude"
      end tell
    end tell
  end if
end tell`
	assert.Equal(t, []string{want}, runner.scripts())
}

func TestOpenTabTerminalApp(t *testing.T) {
	c, runner, _ := newTestController(t, nil)

	err := c.OpenTab(t.Context(), TabRequest{
		App:  "terminal-app",
		Cwd:  "/work/alpha-feat",
		Argv: []string{"/opt/homebrew/bin/tmux", "new-session", "-s", "alpha", "-c", "/work/alpha-feat", "claude"},
	})
	require.NoError(t, err)

	want := `tell application "Terminal"
  activate
  if (count of windows) > 0 then
    do script "cd /work/alpha-feat && /opt/homebrew/bin/tmux new-session -s alpha -c /work/alpha-feat claude" in front window
  else
    do script "cd /work/alpha-feat && /opt/homebrew/bin/tmux new-session -s alpha -c /work/alpha-feat claude"
  end if
end tell`
	assert.Equal(t, []string{want}, runner.scripts())
}

func TestOpenTabDetachedTmux(t *testing.T) {
	for _, name := range pty.InheritedNames(os.Environ()) {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
	t.Setenv("CLAUDECODE", "1")
	t.Setenv("TMUX", "/tmp/tmux-501/default,1,0")
	t.Setenv("AGENTSVIEW_AUTH_TOKEN", "secret")
	t.Setenv("OPENTAB_TEST_KEEP", "kept")
	c, runner, _ := newTestController(t, nil)
	c.shell = func() string { return "/bin/zsh" }

	err := c.OpenTab(t.Context(), TabRequest{
		App:  AppTmux,
		Cwd:  "/work/my repo",
		Argv: []string{"/opt/homebrew/bin/tmux", "new-session", "-s", "my_repo", "-c", "/work/my repo", "claude"},
	})
	require.NoError(t, err)

	require.Len(t, runner.commands(), 1)
	assert.Equal(t, cmd{name: "/bin/zsh", args: []string{"-l", "-i", "-c",
		"unset AGENTSVIEW_AUTH_TOKEN CLAUDECODE TMUX; cd '/work/my repo' && " +
			"/opt/homebrew/bin/tmux new-session -d -s my_repo -c '/work/my repo' claude"}}, runner.commands()[0])
}

func TestOpenTabRefuses(t *testing.T) {
	tests := []struct {
		name  string
		macOS bool
		req   TabRequest
		want  error
	}{
		{"control character in folder", true, TabRequest{App: "iterm", Cwd: "/work/a\x15b", Argv: []string{"claude"}}, ErrInvalidCommand},
		{"control character in command", true, TabRequest{App: "iterm", Cwd: "/work", Argv: []string{"claude", "a\nb"}}, ErrInvalidCommand},
		{"no command", true, TabRequest{App: "iterm", Cwd: "/work"}, ErrInvalidCommand},
		{"terminal that cannot open tabs", true, TabRequest{App: "ghostty", Cwd: "/work", Argv: []string{"claude"}}, ErrUnsupported},
		{"unknown terminal", true, TabRequest{App: "unknown", Cwd: "/work", Argv: []string{"claude"}}, ErrUnsupported},
		{"AppleScript off macOS", false, TabRequest{App: "terminal-app", Cwd: "/work", Argv: []string{"claude"}}, ErrUnsupported},
		{"tmux attach", true, TabRequest{App: AppTmux, Cwd: "/work", Argv: []string{"tmux", "attach-session", "-t", "=main"}}, ErrUnsupported},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, runner, _ := newTestController(t, nil)
			c.macOS = tt.macOS
			err := c.OpenTab(t.Context(), tt.req)
			require.ErrorIs(t, err, tt.want)
			assert.Empty(t, runner.commands())
		})
	}
}

func TestCloseTabTmuxKillsThePane(t *testing.T) {
	c, runner, _ := newTestController(t, standardResponses(""))

	closed, err := c.CloseTab(t.Context(), TabTarget{App: "iterm", TTY: "/dev/ttys005", Tmux: true})
	require.NoError(t, err)
	assert.True(t, closed)
	// The terminal tab shows the tmux client: no AppleScript touches it.
	assert.Equal(t, []string{
		"tmux list-panes -a -F #{pane_tty}\t#{pane_id}\t#{session_name}\t#{window_index}",
		"tmux list-clients -F #{client_tty}\t#{client_pid}\t#{client_session}",
		"tmux kill-pane -t %5",
	}, runner.lines())
}

func TestCloseTabTmuxPaneGone(t *testing.T) {
	c, runner, _ := newTestController(t, standardResponses(""))

	closed, err := c.CloseTab(t.Context(), TabTarget{App: "iterm", TTY: "/dev/ttys077", Tmux: true})
	require.NoError(t, err)
	assert.False(t, closed)
	assert.NotContains(t, runner.lines(), "tmux kill-pane -t %5")
}

func TestCloseTabITerm(t *testing.T) {
	c, runner, _ := newTestController(t, standardResponses("closed\n"))

	closed, err := c.CloseTab(t.Context(), TabTarget{App: "iterm", TTY: "/dev/ttys007"})
	require.NoError(t, err)
	assert.True(t, closed)

	want := `if application id "com.googlecode.iterm2" is not running then return "notfound"
tell application "iTerm"
  repeat with aWindow in windows
    repeat with aTab in tabs of aWindow
      repeat with aSession in sessions of aTab
        if tty of aSession is "/dev/ttys007" then
          close aSession
          return "closed"
        end if
      end repeat
    end repeat
  end repeat
end tell
return "notfound"`
	assert.Equal(t, []string{want}, runner.scripts())
}

func TestCloseTabTerminalApp(t *testing.T) {
	c, runner, _ := newTestController(t, standardResponses("closed\n"))

	closed, err := c.CloseTab(t.Context(), TabTarget{App: "terminal-app", TTY: "/dev/ttys007"})
	require.NoError(t, err)
	assert.True(t, closed)

	want := `if application "Terminal" is not running then return "notfound"
tell application "Terminal"
  set targetWindow to missing value
  repeat with aWindow in windows
    repeat with aTab in tabs of aWindow
      if tty of aTab is "/dev/ttys007" then
        set targetWindow to window id (id of aWindow)
        set targetTab to aTab
        exit repeat
      end if
    end repeat
    if targetWindow is not missing value then exit repeat
  end repeat
  if targetWindow is missing value then return "notfound"
  set byKeystroke to (count of tabs of targetWindow) > 1
  if byKeystroke then
    set selected tab of targetWindow to targetTab
    set index of targetWindow to 1
    activate
  else
    close targetWindow saving no
  end if
end tell
if byKeystroke then
  delay 0.2
  tell application "System Events"
    if not (frontmost of process "Terminal") then return "notfound"
  end tell
  tell application "Terminal"
    if tty of selected tab of front window is not "/dev/ttys007" then return "notfound"
  end tell
  tell application "System Events"
  tell process "Terminal"
    keystroke "w" using command down
  end tell
end tell
end if
delay 0.2
tell application "Terminal"
  repeat with aWindow in windows
    repeat with aTab in tabs of aWindow
      if tty of aTab is "/dev/ttys007" then return "leftopen"
    end repeat
  end repeat
end tell
return "closed"`
	assert.Equal(t, []string{want}, runner.scripts())
}

func TestCloseTabNotClosed(t *testing.T) {
	tests := []struct {
		name   string
		macOS  bool
		target TabTarget
		out    string
		err    error
		want   []string
	}{
		{name: "tab not found", macOS: true, target: TabTarget{App: "terminal-app", TTY: "/dev/ttys007"}, out: "notfound\n", want: []string{"osascript"}},
		{name: "tab still open behind a question", macOS: true, target: TabTarget{App: "terminal-app", TTY: "/dev/ttys007"}, out: "leftopen\n", want: []string{"osascript"}},
		{name: "terminal that cannot close tabs", macOS: true, target: TabTarget{App: "ghostty", TTY: "/dev/ttys007"}},
		{name: "unknown terminal", macOS: true, target: TabTarget{App: "unknown", TTY: "/dev/ttys007"}},
		{name: "AppleScript off macOS", target: TabTarget{App: "iterm", TTY: "/dev/ttys007"}},
		{name: "no tty", macOS: true, target: TabTarget{App: "iterm"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, runner, _ := newTestController(t, standardResponses(tt.out))
			c.macOS = tt.macOS
			closed, err := c.CloseTab(t.Context(), tt.target)
			require.NoError(t, err)
			assert.False(t, closed)
			assert.Equal(t, tt.want, runner.lines())
		})
	}
}

func TestCloseTabReportsScriptFailure(t *testing.T) {
	failure := errors.New("exit status 1")
	c, _, _ := newTestController(t, func(string, []string) (string, error) { return "", failure })

	closed, err := c.CloseTab(t.Context(), TabTarget{App: "iterm", TTY: "/dev/ttys007"})
	require.ErrorIs(t, err, failure)
	assert.False(t, closed)
}

func TestCanOpenTab(t *testing.T) {
	tests := []struct {
		app   string
		macOS bool
		want  error
	}{
		{"iterm", true, nil},
		{"terminal-app", true, nil},
		{AppTmux, true, nil},
		{AppTmux, false, nil},
		{"iterm", false, ErrUnsupported},
		{"terminal-app", false, ErrUnsupported},
		{"ghostty", true, ErrUnsupported},
		{"builtin", true, ErrUnsupported},
		{"unknown", true, ErrUnsupported},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s macOS=%v", tt.app, tt.macOS), func(t *testing.T) {
			c, runner, _ := newTestController(t, nil)
			c.macOS = tt.macOS
			if tt.want == nil {
				assert.NoError(t, c.CanOpenTab(tt.app))
			} else {
				assert.ErrorIs(t, c.CanOpenTab(tt.app), tt.want)
			}
			assert.Empty(t, runner.commands(), "nothing runs")
		})
	}
}
