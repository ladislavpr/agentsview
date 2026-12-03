package live

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

const editorHelper = "/Applications/Editor.app/Contents/Frameworks/Editor Helper (Plugin).app/Contents/MacOS/Editor Helper (Plugin)"

func TestParseProcessTree(t *testing.T) {
	out := "  PID  PPID  %CPU TTY      COMM\n" +
		"    1     0   0.0 ??       /sbin/launchd\n" +
		"  101    50  12,5 ttys001  claude\n" +
		"  102    60   0.0 pts/3    " + editorHelper + "\n" +
		"garbage\n"
	assert.Equal(t, map[int]process{
		1:   {ppid: 0, cpu: 0, comm: "/sbin/launchd"},
		101: {ppid: 50, cpu: 12.5, tty: "/dev/ttys001", comm: "claude"},
		102: {ppid: 60, cpu: 0, tty: "/dev/pts/3", comm: editorHelper},
	}, parseProcessTree(out))
}

func TestClaudePIDs(t *testing.T) {
	tests := []struct {
		name string
		tree map[int]process
		want []int
	}{
		{"claude processes", map[int]process{
			100: {ppid: 50, comm: "claude"}, 50: {ppid: 10, comm: "zsh"},
			200: {ppid: 150, comm: "claude"}, 10: {ppid: 1, comm: "iTerm2"},
		}, []int{100, 200}},
		{"none", map[int]process{50: {ppid: 10, comm: "zsh"}}, nil},
		{"full path", map[int]process{100: {ppid: 50, comm: "/opt/tools/bin/claude"}}, []int{100}},
		{"not a partial name", map[int]process{100: {ppid: 50, comm: "claude-code"}}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, claudePIDs(tt.tree))
		})
	}
}

func TestParseLsofCwds(t *testing.T) {
	assert.Equal(t, map[int]string{12: "/home/dev/repo", 34: "/tmp"},
		parseLsofCwds("p12\nfcwd\nn/home/dev/repo\np34\nfcwd\nn/tmp\n"))
	assert.Empty(t, parseLsofCwds(""))
}

func TestMatchTerminal(t *testing.T) {
	tests := []struct {
		comm string
		want terminalApp
		ok   bool
	}{
		{"iTerm2", appITerm, true},
		{"/Applications/iTerm.app/Contents/MacOS/iTerm2", appITerm, true},
		{"iTermServer-3.5.14", appITerm, true},
		{"Terminal", appTerminal, true},
		{"ghostty", appGhostty, true},
		{"wezterm-gui", appWezTerm, true},
		{"kitty", appKitty, true},
		{"alacritty", appAlacrity, true},
		{"cmux", appCmux, true},
		{"sshd", terminalApp{}, false},
		{"", terminalApp{}, false},
	}
	for _, tt := range tests {
		got, ok := matchTerminal(tt.comm)
		assert.Equal(t, tt.ok, ok, tt.comm)
		assert.Equal(t, tt.want, got, tt.comm)
	}
}

func TestFindTerminalInTree(t *testing.T) {
	tests := []struct {
		name string
		tree map[int]process
		want terminalApp
	}{
		{"walks up to iTerm2", map[int]process{
			100: {ppid: 50, comm: "claude"}, 50: {ppid: 30, comm: "zsh"},
			30: {ppid: 10, comm: "login"}, 10: {ppid: 1, comm: "iTerm2"},
		}, appITerm},
		{"walks up to Terminal", map[int]process{
			100: {ppid: 50, comm: "claude"}, 50: {ppid: 10, comm: "bash"}, 10: {ppid: 1, comm: "Terminal"},
		}, appTerminal},
		{"unknown without a terminal ancestor", map[int]process{
			100: {ppid: 50, comm: "claude"}, 50: {ppid: 10, comm: "zsh"}, 10: {ppid: 1, comm: "sshd"},
		}, appUnknown},
		{"a cycle stops", map[int]process{100: {ppid: 100, comm: "claude"}}, appUnknown},
		{"empty tree", map[int]process{}, appUnknown},
		{"full paths", map[int]process{
			100: {ppid: 50, comm: "claude"}, 50: {ppid: 10, comm: "/bin/zsh"},
			10: {ppid: 1, comm: "/Applications/Ghostty.app/Contents/MacOS/ghostty"},
		}, appGhostty},
		{"stops at init", map[int]process{
			100: {ppid: 50, comm: "claude"}, 50: {ppid: 1, comm: "zsh"}, 1: {ppid: 0, comm: "launchd"},
		}, appUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, findTerminalInTree(100, tt.tree))
		})
	}
}

func TestFindHostApp(t *testing.T) {
	editor := map[int]process{
		100: {ppid: 50, comm: "/opt/editor/extensions/claude-code/native-binary/claude"},
		50:  {ppid: 10, comm: editorHelper},
		10:  {ppid: 1, comm: "/Applications/Editor.app/Contents/MacOS/Editor"},
	}
	assert.Equal(t, "/Applications/Editor.app", findHostApp(100, editor))
	assert.Empty(t, findHostApp(100, map[int]process{
		100: {ppid: 50, comm: "claude"}, 50: {ppid: 1, comm: "/usr/sbin/sshd"},
	}))
}

func TestIsOrphaned(t *testing.T) {
	detached := map[int]process{100: {ppid: 200, comm: "claude"}, 200: {ppid: 1, comm: "zsh"}}
	tests := []struct {
		name      string
		pid       int
		tree      map[int]process
		inTmux    bool
		hasClient bool
		want      bool
	}{
		{"a known terminal ancestor", 100, map[int]process{
			100: {ppid: 200, comm: "claude"}, 200: {ppid: 300, comm: "zsh"}, 300: {ppid: 1, comm: "iTerm2"},
		}, false, false, false},
		{"no terminal ancestor", 100, detached, false, false, true},
		{"tmux with a client", 100, detached, true, true, false},
		{"detached tmux", 100, detached, true, false, true},
		{"not in the tree", 999, map[int]process{}, false, false, false},
		{"over ssh", 100, map[int]process{
			100: {ppid: 200, comm: "claude"}, 200: {ppid: 300, comm: "bash"}, 300: {ppid: 1, comm: "sshd"},
		}, false, false, false},
		{"inside an app", 100, map[int]process{
			100: {ppid: 200, comm: "claude"}, 200: {ppid: 1, comm: editorHelper},
		}, false, false, false},
		{"ends at init", 100, map[int]process{
			100: {ppid: 200, comm: "claude"}, 200: {ppid: 1, comm: "zsh"}, 1: {ppid: 0, comm: "launchd"},
		}, false, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isOrphaned(tt.pid, tt.tree, tt.inTmux, tt.hasClient))
		})
	}
}

func TestPlaceSession(t *testing.T) {
	// The claude process runs under the tmux server; the client runs in iTerm.
	tree := map[int]process{
		100: {ppid: 300, tty: "/dev/ttys005", comm: "claude"},
		300: {ppid: 1, comm: "tmux"},
		400: {ppid: 1, comm: "/Applications/iTerm.app/Contents/MacOS/iTerm2"},
		500: {ppid: 400, tty: "/dev/ttys003", comm: "tmux"},
		600: {ppid: 10, comm: "claude"},
		10:  {ppid: 1, comm: "/Applications/Editor.app/Contents/MacOS/Editor"},
	}
	panes := parseTmuxPanes("/dev/ttys005\t%5\tmain\t1\t0\n")
	clients := parseTmuxClients("/dev/ttys003\t500\tmain\n")

	assert.Equal(t, placement{terminal: Terminal{
		App: "iterm", AppName: "iTerm2", TTY: "/dev/ttys003",
		Tmux: &TmuxPane{Session: "main", Window: 1, Pane: 0},
	}}, placeSession(100, tree, panes, clients))

	assert.Equal(t, placement{
		terminal: Terminal{App: "unknown", AppName: "Unknown", Tmux: &TmuxPane{Session: "main", Window: 1, Pane: 0}},
		orphaned: true,
	}, placeSession(100, tree, panes, nil), "detached tmux session")

	// No tty: an editor extension's session, remembered by its app.
	assert.Equal(t, placement{terminal: Terminal{
		App: "unknown", AppName: "Unknown", HostApp: "/Applications/Editor.app",
	}}, placeSession(600, tree, panes, clients))
}
