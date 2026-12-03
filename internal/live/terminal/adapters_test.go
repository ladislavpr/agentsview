package terminal

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEscapeForAppleScript(t *testing.T) {
	tests := []struct{ in, want string }{
		{`hello "world"`, `hello \"world\"`},
		{`back\slash`, `back\\slash`},
		{"normal text", "normal text"},
		{"a\nb\rc\td", `a\nb\rc\td`},
		{`" & (do shell script "id") & "`, `\" & (do shell script \"id\") & \"`},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, escapeForAppleScript(tt.in), tt.in)
	}
}

func TestSystemEventsKey(t *testing.T) {
	tests := []struct{ key, want string }{
		{"return", "keystroke return"},
		{"escape", "key code 53"},
		{"up", "key code 126"},
		{"down", "key code 125"},
		{"tab", "key code 48"},
		{"space", `keystroke " "`},
		{"y", `keystroke "y"`},
		{"7", `keystroke "7"`},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, systemEventsKey(tt.key), tt.key)
	}
}

func TestValidKey(t *testing.T) {
	for _, key := range []string{"return", "escape", "up", "down", "tab", "space", "y", "N", "1"} {
		assert.True(t, ValidKey(key), key)
	}
	for _, key := range []string{`\" & (do shell script "id") --`, `"`, "yes", "", "Return", "é", "\n", " "} {
		assert.False(t, ValidKey(key), key)
	}
}

func TestReplyText(t *testing.T) {
	tests := []struct {
		in, want string
		ok       bool
	}{
		{"fix the tests", "fix the tests", true},
		{"looks good\n", "looks good", true},
		{"looks good\r\n", "looks good", true},
		{"naïve café", "naïve café", true},
		{"", "", false},
		{"\n", "", false},
		{"two\nlines", "", false},
		{"tab\there", "", false},
		{"escape\x1b[A", "", false},
		{"interrupt\x03", "", false},
		{"del\x7f", "", false},
		{"c1\u0085", "", false},
		{"bad \xff utf8", "", false},
	}
	for _, tt := range tests {
		got, ok := replyText(tt.in)
		assert.Equal(t, tt.ok, ok, "%q", tt.in)
		assert.Equal(t, tt.want, got, "%q", tt.in)
	}
}

func TestITerm(t *testing.T) {
	iterm := session("s1", "iterm", "iTerm2", false)

	t.Run("focus selects the session by tty and activates iTerm", func(t *testing.T) {
		c, runner, _ := newTestController(t, standardResponses(""), iterm)
		require.NoError(t, errOf(c.Focus(t.Context(), "s1")))
		require.Len(t, runner.scripts(), 1)
		script := runner.scripts()[0]
		assert.Contains(t, script, "tell application \"iTerm\"\n  activate\n")
		assert.Contains(t, script, `if tty of aSession is "/dev/ttys005" then`)
		assert.Contains(t, script, "select aSession")
		assert.NotContains(t, script, "return", "a return would end a composed script before its action")
	})

	t.Run("raise never launches or activates iTerm", func(t *testing.T) {
		c, runner, _ := newTestController(t, standardResponses("false"), iterm)
		require.NoError(t, errOf(c.Raise(t.Context(), "s1")))
		require.Len(t, runner.scripts(), 1)
		script := runner.scripts()[0]
		assert.Regexp(t, `^if application id "com.googlecode.iterm2" is not running then return false\n`, script)
		assert.Contains(t, script, `if tty of aSession is "/dev/ttys005" then`)
		assert.Contains(t, script, "if miniaturized of aWindow or not (visible of aWindow) then return false")
		assert.Less(t, strings.Index(script, "if frontmost then return false"), strings.Index(script, "repeat with aWindow"),
			"leaves the windows alone while iTerm is the active app")
		assert.NotContains(t, script, "activate")
	})

	t.Run("text is typed without a newline, then Enter after a pause", func(t *testing.T) {
		c, runner, _ := newTestController(t, standardResponses(""), iterm)
		require.NoError(t, c.SendText(t.Context(), "s1", `say "hi" \o/`))
		require.Len(t, runner.scripts(), 1)
		assert.Regexp(t, `write text "say \\"hi\\" \\\\o/" newline NO\s+delay 0\.3\s+write text ""`, runner.scripts()[0])
	})

	keys := []struct{ key, want string }{
		{"return", `write text ""`},
		{"escape", `write text (ASCII character 27) newline NO`},
		{"y", `write text "y" newline NO`},
	}
	for _, tt := range keys {
		t.Run("key "+tt.key+" is written without focus", func(t *testing.T) {
			c, runner, _ := newTestController(t, standardResponses(""), iterm)
			require.NoError(t, c.SendKey(t.Context(), "s1", tt.key))
			require.Len(t, runner.scripts(), 1)
			assert.Contains(t, runner.scripts()[0], "tell aSession\n            "+tt.want+"\n")
			assert.NotContains(t, runner.scripts()[0], "activate")
		})
	}

	t.Run("arrow keys focus the session and go through System Events", func(t *testing.T) {
		c, runner, _ := newTestController(t, standardResponses(""), iterm)
		require.NoError(t, c.SendKey(t.Context(), "s1", "up"))
		require.Len(t, runner.scripts(), 1)
		script := runner.scripts()[0]
		assert.Contains(t, script, "activate")
		assert.Contains(t, script, "end tell\ndelay 0.2\ntell application \"System Events\"\n  tell process \"iTerm2\"\n    key code 126\n")
	})
}

func TestTerminalApp(t *testing.T) {
	c, runner, _ := newTestController(t, standardResponses(""), session("s1", "terminal-app", "Terminal", false))

	require.NoError(t, c.SendText(t.Context(), "s1", `it's "done"`))
	require.NoError(t, c.SendKey(t.Context(), "s1", "escape"))

	scripts := runner.scripts()
	require.Len(t, scripts, 2)
	focus := terminalAppFocusScript("/dev/ttys005")
	assert.Contains(t, focus, `if tty of aTab is "/dev/ttys005" then`)
	assert.Equal(t, focus+"\ndelay 0.2\n"+`tell application "System Events"
  tell process "Terminal"
    keystroke "it's \"done\""
    keystroke return
  end tell
end tell`, scripts[0])
	assert.Equal(t, focus+"\ndelay 0.2\n"+`tell application "System Events"
  tell process "Terminal"
    key code 53
  end tell
end tell`, scripts[1])
}

func TestGenericTerminals(t *testing.T) {
	for _, app := range []struct{ id, name string }{{"ghostty", "Ghostty"}, {"warp", "Warp"}, {"alacritty", "Alacritty"}} {
		t.Run(app.id, func(t *testing.T) {
			c, runner, _ := newTestController(t, standardResponses(""), session("s1", app.id, app.name, false))

			require.NoError(t, errOf(c.Focus(t.Context(), "s1")))
			require.NoError(t, c.SendKey(t.Context(), "s1", "return"))

			cmds := runner.commands()
			require.Len(t, cmds, 4)
			assert.Equal(t, cmd{"open", []string{"-a", app.name}}, cmds[1])
			assert.Equal(t, `tell application "`+app.name+`" to activate
delay 0.2
tell application "System Events"
  tell process "`+app.name+`"
    keystroke return
  end tell
end tell`, cmds[3].script())
		})
	}
}

const kittyLs = `[{"tabs":[{"windows":[
  {"id":5,"pid":100,"foreground_processes":[{"pid":200}]},
  {"id":7,"pid":300,"foreground_processes":[{"pid":4242}]},
  {"id":9,"pid":400,"foreground_processes":[{"pid":500}]}
]}]}]`

// kittyTmuxLs is kitty showing a tmux client: the claude process inside
// tmux is none of its windows' processes.
const kittyTmuxLs = `[{"tabs":[{"windows":[
  {"id":5,"pid":100,"foreground_processes":[{"pid":200}]},
  {"id":9,"pid":400,"foreground_processes":[{"pid":500}]}
]}]}]`

func kittyResponses(ls string, kittenErr error) func(string, []string) (string, error) {
	return func(name string, args []string) (string, error) {
		if name == "kitten" {
			if kittenErr != nil {
				return "", kittenErr
			}
			if args[3] == "ls" {
				return ls, nil
			}
			return "", nil
		}
		return standardResponses("")(name, args)
	}
}

func TestKitty(t *testing.T) {
	kitty := session("s1", "kitty", "kitty", false)
	kitten := func(args ...string) string {
		return cmd{"kitten", append([]string{"@", "--to", "unix:/tmp/kitty-test"}, args...)}.line()
	}

	tests := []struct {
		name     string
		session  string
		tmux     bool
		kittyErr error
		notMacOS bool
		op       func(*Controller) error
		want     []string
		wantErr  error
	}{
		{
			name: "focus finds the window by the claude pid",
			op:   func(c *Controller) error { return errOf(c.Focus(t.Context(), "s1")) },
			want: []string{"ps -o tty= -o comm= -p 4242", kitten("ls"), kitten("focus-window", "--match", "id:7"), "open -a kitty"},
		},
		{
			name: "focus in tmux finds the window by the tmux client pid",
			tmux: true,
			op:   func(c *Controller) error { return errOf(c.Focus(t.Context(), "s1")) },
			want: []string{
				"ps -o tty= -o comm= -p 4242",
				"tmux list-panes -a -F #{pane_tty}\t#{pane_id}\t#{session_name}\t#{window_index}",
				"tmux list-clients -F #{client_tty}\t#{client_pid}\t#{client_session}",
				"tmux select-window -t =main:1",
				"tmux select-pane -t %5",
				kitten("ls"),
				kitten("focus-window", "--match", "id:9"),
				"open -a kitty",
			},
		},
		{
			name:     "focus still brings kitty forward without remote control",
			kittyErr: errors.New("remote control is disabled"),
			op:       func(c *Controller) error { return errOf(c.Focus(t.Context(), "s1")) },
			want:     []string{"ps -o tty= -o comm= -p 4242", kitten("ls"), "open -a kitty"},
		},
		{
			name: "text keeps backslashes from reading as escapes",
			op:   func(c *Controller) error { return c.SendText(t.Context(), "s1", `-a \x03 b`) },
			want: []string{"ps -o tty= -o comm= -p 4242", kitten("ls"), kitten("send-text", "--match", "id:7", "--", `-a \\x03 b`+"\n")},
		},
		{
			name: "named keys go as kitty keys",
			op:   func(c *Controller) error { return c.SendKey(t.Context(), "s1", "return") },
			want: []string{"ps -o tty= -o comm= -p 4242", kitten("ls"), kitten("send-key", "--match", "id:7", "enter")},
		},
		{
			name: "letters go as text",
			op:   func(c *Controller) error { return c.SendKey(t.Context(), "s1", "y") },
			want: []string{"ps -o tty= -o comm= -p 4242", kitten("ls"), kitten("send-text", "--match", "id:7", "--", "y")},
		},
		{
			name:     "keys fall back to System Events without remote control",
			kittyErr: errors.New("remote control is disabled"),
			op:       func(c *Controller) error { return c.SendKey(t.Context(), "s1", "y") },
			want:     []string{"ps -o tty= -o comm= -p 4242", kitten("ls"), "osascript"},
		},
		{
			name:     "no fallback off macOS",
			kittyErr: errors.New("remote control is disabled"),
			notMacOS: true,
			op:       func(c *Controller) error { return c.SendText(t.Context(), "s1", "hi") },
			want:     []string{"ps -o tty= -o comm= -p 4242", kitten("ls")},
			wantErr:  ErrNoTerminal,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, ls := kitty, kittyLs
			if tt.tmux {
				s, ls = session("s1", "kitty", "kitty", true), kittyTmuxLs
			}
			c, runner, _ := newTestController(t, kittyResponses(ls, tt.kittyErr), s)
			c.macOS = !tt.notMacOS
			err := tt.op(c)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.want, runner.lines())
		})
	}
}

func TestWezTerm(t *testing.T) {
	panes := `[{"pane_id":3,"tty_name":"/dev/ttys001"},{"pane_id":8,"tty_name":"/dev/ttys005"}]`
	respond := func(name string, args []string) (string, error) {
		if name == "wezterm" && args[1] == "list" {
			return panes, nil
		}
		return standardResponses("")(name, args)
	}
	sendText := func(data string) cmd {
		return cmd{"wezterm", []string{"cli", "send-text", "--pane-id", "8", "--no-paste", "--", data}}
	}

	c, runner, _ := newTestController(t, respond, session("s1", "wezterm", "WezTerm", false))
	require.NoError(t, errOf(c.Focus(t.Context(), "s1")))
	require.NoError(t, c.SendText(t.Context(), "s1", "-v please"))
	require.NoError(t, c.SendKey(t.Context(), "s1", "up"))
	require.NoError(t, c.SendKey(t.Context(), "s1", "n"))

	var got []cmd
	for _, c := range runner.commands() {
		listing := c.name == "wezterm" && c.args[1] == "list"
		if c.name != "ps" && !listing {
			got = append(got, c)
		}
	}
	assert.Equal(t, []cmd{
		{"wezterm", []string{"cli", "activate-pane", "--pane-id", "8"}},
		{"open", []string{"-a", "WezTerm"}},
		sendText("-v please\n"),
		sendText("\x1b[A"),
		sendText("n"),
	}, got)
}

func TestCmux(t *testing.T) {
	file := filepath.Join(t.TempDir(), "session.json")
	require.NoError(t, os.WriteFile(file, []byte(`{"windows":[{"tabManager":{"workspaces":[
	  {"panels":[{"id":"P-1","ttyName":"ttys001"},{"id":"P-5","ttyName":"ttys005"}]}
	]}}]}`), 0o600))

	c, runner, _ := newTestController(t, standardResponses(""), session("s1", "cmux", "Cmux", false))
	c.cmuxSessionFile = func() string { return file }
	require.NoError(t, errOf(c.Focus(t.Context(), "s1")))
	require.NoError(t, c.SendText(t.Context(), "s1", `ok "go"`))

	scripts := runner.scripts()
	require.Len(t, scripts, 2)
	assert.Contains(t, scripts[0], `set targetId to "P-5"`)
	assert.Contains(t, scripts[0], "select tab tb\n          delay 0.15\n          focus t\n")
	assert.Contains(t, scripts[1], `input text "ok \"go\"\n" to t`)

	t.Run("without the session file it activates cmux", func(t *testing.T) {
		c, runner, _ := newTestController(t, standardResponses(""), session("s1", "cmux", "Cmux", false))
		require.NoError(t, c.SendKey(t.Context(), "s1", "return"))
		require.Len(t, runner.scripts(), 1)
		assert.Equal(t, `tell application "cmux" to activate
tell application "System Events"
  tell process "cmux"
    keystroke return
  end tell
end tell`, runner.scripts()[0])
	})
}
