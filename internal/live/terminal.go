package live

import (
	"regexp"
	"strconv"
	"strings"
)

type terminalApp struct {
	id, name string
}

var (
	appITerm    = terminalApp{"iterm", "iTerm2"}
	appTerminal = terminalApp{"terminal-app", "Terminal"}
	appGhostty  = terminalApp{"ghostty", "Ghostty"}
	appKitty    = terminalApp{"kitty", "kitty"}
	appWezTerm  = terminalApp{"wezterm", "WezTerm"}
	appAlacrity = terminalApp{"alacritty", "Alacritty"}
	appWarp     = terminalApp{"warp", "Warp"}
	appCmux     = terminalApp{"cmux", "Cmux"}
	appUnknown  = terminalApp{"unknown", "Unknown"}
)

// knownTerminals maps a lowercased process name to its terminal app, in the
// order fuzzy matching tries them.
var knownTerminals = []struct {
	process string
	app     terminalApp
}{
	{"iterm2", appITerm},
	{"terminal", appTerminal},
	{"ghostty", appGhostty},
	{"kitty", appKitty},
	{"wezterm-gui", appWezTerm},
	{"wezterm", appWezTerm},
	{"alacritty", appAlacrity},
	{"warp", appWarp},
	{"cmux", appCmux},
}

// matchTerminal matches a process command against the known terminals,
// including full paths ("/Applications/iTerm.app/Contents/MacOS/iTerm2")
// and versioned helper processes ("iTermServer-3.5.14").
func matchTerminal(comm string) (terminalApp, bool) {
	lower := strings.ToLower(commBase(comm))
	if lower == "" {
		return terminalApp{}, false
	}
	for _, k := range knownTerminals {
		if lower == k.process {
			return k.app, true
		}
	}
	for _, k := range knownTerminals {
		if strings.Contains(lower, k.process) {
			return k.app, true
		}
	}
	lowerComm := strings.ToLower(comm)
	for _, k := range []struct {
		part string
		app  terminalApp
	}{
		{"iterm", appITerm},
		{"ghostty", appGhostty},
		{"kitty", appKitty},
		{"wezterm", appWezTerm},
		{"alacritty", appAlacrity},
		{"warp", appWarp},
		{"cmux", appCmux},
	} {
		if strings.Contains(lowerComm, k.part) {
			return k.app, true
		}
	}
	return terminalApp{}, false
}

// findTerminalInTree walks up the process tree from pid and returns the
// first ancestor (or pid itself) that is a known terminal.
func findTerminalInTree(pid int, tree map[int]process) terminalApp {
	visited := map[int]bool{}
	for current := pid; current > 1 && !visited[current]; {
		visited[current] = true
		p, ok := tree[current]
		if !ok {
			break
		}
		if app, ok := matchTerminal(p.comm); ok {
			return app
		}
		current = p.ppid
	}
	return appUnknown
}

// appBundle matches the outermost app bundle in a process path; a helper
// inside another app's bundle counts as that app.
var appBundle = regexp.MustCompile(`^(/.+?\.app)/Contents/`)

// findHostApp returns the app bundle the nearest ancestor runs in, such as
// an editor whose Claude Code extension or integrated terminal started the
// session, or "" when none does.
func findHostApp(pid int, tree map[int]process) string {
	visited := map[int]bool{}
	for current := pid; current > 1 && !visited[current]; {
		visited[current] = true
		p, ok := tree[current]
		if !ok {
			break
		}
		if m := appBundle.FindStringSubmatch(p.comm); m != nil {
			return m[1]
		}
		current = p.ppid
	}
	return ""
}

// isOrphaned reports whether no terminal shows the session any more. In
// tmux, a session is orphaned when its tmux session has no attached client.
// Otherwise it is orphaned when neither a known terminal, an app bundle nor
// an ssh ancestor owns it: its terminal closed and it was reparented to init.
func isOrphaned(pid int, tree map[int]process, inTmux, tmuxHasClient bool) bool {
	if inTmux {
		return !tmuxHasClient
	}
	if _, ok := tree[pid]; !ok {
		return false
	}
	if findTerminalInTree(pid, tree) != appUnknown {
		return false
	}
	if findHostApp(pid, tree) != "" {
		return false
	}
	visited := map[int]bool{}
	for current := pid; current > 1 && !visited[current]; {
		visited[current] = true
		p, ok := tree[current]
		if !ok {
			break
		}
		switch strings.ToLower(commBase(p.comm)) {
		case "sshd", "ssh":
			return false
		}
		current = p.ppid
	}
	return true
}

type tmuxPane struct {
	session string
	window  int
	pane    int
}

type tmuxClient struct {
	tty     string
	pid     int
	session string
}

var (
	tmuxPanesArgs   = []string{"list-panes", "-a", "-F", "#{pane_tty}\t#{pane_id}\t#{session_name}\t#{window_index}\t#{pane_index}"}
	tmuxClientsArgs = []string{"list-clients", "-F", "#{client_tty}\t#{client_pid}\t#{client_session}"}
)

// parseTmuxPanes parses `tmux list-panes -a` output into panes by tty.
func parseTmuxPanes(out string) map[string]tmuxPane {
	panes := map[string]tmuxPane{}
	for line := range strings.SplitSeq(out, "\n") {
		parts := strings.Split(strings.TrimSpace(line), "\t")
		if len(parts) < 5 {
			continue
		}
		window, errW := strconv.Atoi(parts[3])
		pane, errP := strconv.Atoi(parts[4])
		if errW != nil || errP != nil {
			continue
		}
		panes[normalizeTTY(parts[0])] = tmuxPane{session: parts[2], window: window, pane: pane}
	}
	return panes
}

// parseTmuxClients parses `tmux list-clients` output.
func parseTmuxClients(out string) []tmuxClient {
	var clients []tmuxClient
	for line := range strings.SplitSeq(out, "\n") {
		parts := strings.Split(strings.TrimSpace(line), "\t")
		if len(parts) < 3 {
			continue
		}
		pid, err := strconv.Atoi(parts[1])
		if err != nil {
			continue
		}
		clients = append(clients, tmuxClient{tty: normalizeTTY(parts[0]), pid: pid, session: parts[2]})
	}
	return clients
}

// placement is where a session shows and whether anything shows it.
type placement struct {
	terminal Terminal
	orphaned bool
}

// placeSession works out a session's terminal and orphan state. In tmux the
// tab is the tmux client's, and its terminal app is found from the client.
func placeSession(pid int, tree map[int]process, panes map[string]tmuxPane, clients []tmuxClient) placement {
	tty := tree[pid].tty
	pane, inTmux := panes[tty]
	if tty == "" {
		inTmux = false
	}
	if !inTmux {
		app := findTerminalInTree(pid, tree)
		t := Terminal{App: app.id, AppName: app.name, TTY: tty}
		if app == appUnknown {
			t.HostApp = findHostApp(pid, tree)
		}
		return placement{terminal: t, orphaned: isOrphaned(pid, tree, false, false)}
	}
	t := Terminal{
		App:     appUnknown.id,
		AppName: appUnknown.name,
		Tmux:    &TmuxPane{Session: pane.session, Window: pane.window, Pane: pane.pane},
	}
	hasClient := false
	for _, c := range clients {
		if c.session != pane.session {
			continue
		}
		hasClient = true
		if c.pid > 0 {
			app := findTerminalInTree(c.pid, tree)
			t.App, t.AppName, t.TTY = app.id, app.name, c.tty
		}
		break
	}
	return placement{terminal: t, orphaned: isOrphaned(pid, tree, true, hasClient)}
}
