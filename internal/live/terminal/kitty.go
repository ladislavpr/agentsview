package terminal

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// kittyAdapter drives kitty through its remote control (kitten @), finding
// the window whose process or foreground process is the session's (the
// tmux client's in tmux). Without remote control it falls back to System
// Events on macOS.
type kittyAdapter struct{}

// kittyKeys maps named keys to kitty key names; letters and digits are
// sent as text.
var kittyKeys = map[string]string{
	"return": "enter", "escape": "escape", "up": "up", "down": "down", "tab": "tab", "space": "space",
}

// kittyTextEscaper keeps kitty from reading escapes in typed text: send-text
// expands backslash escapes such as \x1b, which would let a reply carry the
// control characters SendText refuses.
var kittyTextEscaper = strings.NewReplacer(`\`, `\\`)

// defaultKittySocket returns kitty's remote-control address: the one
// KITTY_LISTEN_ON names, else the first kitty-* socket in /tmp, where kitty
// puts it by default. "" when there is none.
func defaultKittySocket() string {
	if addr := os.Getenv("KITTY_LISTEN_ON"); addr != "" {
		return addr
	}
	matches, err := filepath.Glob("/tmp/kitty-*")
	if err != nil || len(matches) == 0 {
		return ""
	}
	return "unix:" + matches[0]
}

// kitten runs a remote-control command against kitty's socket.
func (c *Controller) kitten(ctx context.Context, args ...string) ([]byte, error) {
	socket := c.kittySocket()
	if socket == "" {
		return nil, ErrNoTerminal
	}
	out, err := c.output(ctx, kittenTimeout, c.kittenBin, append([]string{"@", "--to", socket}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("terminal: kitten: %w", err)
	}
	return out, nil
}

// kittyOSWindow is the part of `kitten @ ls` output the adapter reads.
type kittyOSWindow struct {
	Tabs []struct {
		Windows []kittyWindowInfo `json:"windows"`
	} `json:"tabs"`
}

type kittyWindowInfo struct {
	ID                  int            `json:"id"`
	PID                 int            `json:"pid"`
	ForegroundProcesses []kittyProcess `json:"foreground_processes"`
}

type kittyProcess struct {
	PID int `json:"pid"`
}

// shows reports whether the window runs pid or has it in the foreground.
func (w kittyWindowInfo) shows(pid int) bool {
	return w.PID == pid || slices.ContainsFunc(w.ForegroundProcesses, func(p kittyProcess) bool { return p.PID == pid })
}

// kittyWindow returns the ID of the kitty window showing the session, or
// false when remote control is off or no window shows it.
func (c *Controller) kittyWindow(ctx context.Context, t target) (int, bool) {
	out, err := c.kitten(ctx, "ls")
	if err != nil {
		return 0, false
	}
	var osWindows []kittyOSWindow
	if err := json.Unmarshal(out, &osWindows); err != nil {
		return 0, false
	}
	for _, pid := range t.pids() {
		for _, osWindow := range osWindows {
			for _, tab := range osWindow.Tabs {
				for _, w := range tab.Windows {
					if w.shows(pid) {
						return w.ID, true
					}
				}
			}
		}
	}
	return 0, false
}

func kittyMatch(id int) string { return "id:" + strconv.Itoa(id) }

func (kittyAdapter) focus(ctx context.Context, c *Controller, t target) error {
	id, found := c.kittyWindow(ctx, t)
	var focusErr error
	if found {
		_, focusErr = c.kitten(ctx, "focus-window", "--match", kittyMatch(id))
	}
	if c.macOS {
		// focus-window picks the window inside kitty; open brings kitty
		// itself forward, also when remote control is off.
		return c.command(ctx, "open", "-a", "kitty")
	}
	if !found {
		return ErrNoTerminal
	}
	return focusErr
}

func (kittyAdapter) sendText(ctx context.Context, c *Controller, t target, text string) error {
	if id, found := c.kittyWindow(ctx, t); found {
		_, err := c.kitten(ctx, "send-text", "--match", kittyMatch(id), "--", kittyTextEscaper.Replace(text)+"\n")
		if err == nil || !c.macOS {
			return err
		}
	} else if !c.macOS {
		return ErrNoTerminal
	}
	return genericAdapter{}.sendText(ctx, c, t, text)
}

func (kittyAdapter) sendKey(ctx context.Context, c *Controller, t target, key string) error {
	if id, found := c.kittyWindow(ctx, t); found {
		var err error
		if name, ok := kittyKeys[key]; ok {
			_, err = c.kitten(ctx, "send-key", "--match", kittyMatch(id), name)
		} else {
			_, err = c.kitten(ctx, "send-text", "--match", kittyMatch(id), "--", key)
		}
		if err == nil || !c.macOS {
			return err
		}
	} else if !c.macOS {
		return ErrNoTerminal
	}
	return genericAdapter{}.sendKey(ctx, c, t, key)
}
