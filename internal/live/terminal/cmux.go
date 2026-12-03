package terminal

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"os"
	"strings"
)

// cmuxAdapter drives cmux through AppleScript. cmux's session file maps
// each terminal panel's tty to its ID, which its AppleScript dictionary
// addresses.
type cmuxAdapter struct{}

// cmuxTerminalID returns the ID of the cmux terminal with the tty, or ""
// when the session file is missing or lists none.
func (c *Controller) cmuxTerminalID(tty string) string {
	path := c.cmuxSessionFile()
	if path == "" || tty == "" {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var session struct {
		Windows []struct {
			TabManager struct {
				Workspaces []struct {
					Panels []struct {
						ID      string `json:"id"`
						TTYName string `json:"ttyName"`
					} `json:"panels"`
				} `json:"workspaces"`
			} `json:"tabManager"`
		} `json:"windows"`
	}
	if err := json.Unmarshal(data, &session); err != nil {
		return ""
	}
	name := strings.TrimPrefix(tty, "/dev/")
	for _, w := range session.Windows {
		for _, ws := range w.TabManager.Workspaces {
			for _, p := range ws.Panels {
				if p.TTYName == name {
					return p.ID
				}
			}
		}
	}
	return ""
}

// cmuxTerminalScript selects the workspace holding the terminal with the
// ID, then runs action on the terminal, t.
func cmuxTerminalScript(id, action string) string {
	return fmt.Sprintf(`tell application "cmux"
  set targetId to "%s"
  repeat with w in every window
    repeat with tb in every tab of w
      repeat with t in every terminal of tb
        if id of t is targetId then
          select tab tb
          delay 0.15
          %s
          return
        end if
      end repeat
    end repeat
  end repeat
end tell`, escapeForAppleScript(id), action)
}

func (cmuxAdapter) focus(ctx context.Context, c *Controller, t target) error {
	script := activateScript("cmux")
	if id := c.cmuxTerminalID(t.tty); id != "" {
		script = cmuxTerminalScript(id, "focus t")
	}
	_, err := c.osascript(ctx, script)
	return err
}

func (cmuxAdapter) sendText(ctx context.Context, c *Controller, t target, text string) error {
	typed := escapeForAppleScript(text + "\n")
	// System Events types into the front app, so cmux comes forward first.
	script := withFocusDelay(activateScript("cmux"), systemEventsScript("cmux", fmt.Sprintf(`keystroke "%s"`, typed)))
	if id := c.cmuxTerminalID(t.tty); id != "" {
		script = cmuxTerminalScript(id, fmt.Sprintf(`input text "%s" to t`, typed))
	}
	_, err := c.osascript(ctx, script)
	return err
}

func (cmuxAdapter) sendKey(ctx context.Context, c *Controller, t target, key string) error {
	press := systemEventsScript("cmux", systemEventsKey(key))
	script := activateScript("cmux") + "\n" + press
	if id := c.cmuxTerminalID(t.tty); id != "" {
		// Focus the terminal first: System Events types into the focused
		// one.
		script = cmuxTerminalScript(id, "focus t\n          delay 0.1\n"+press)
	}
	_, err := c.osascript(ctx, script)
	return err
}
