package terminal

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"os"
	"os/exec"
	"strconv"
)

// weztermAdapter drives WezTerm through its CLI, finding the pane by its
// tty. When no pane matches it falls back to System Events on macOS.
type weztermAdapter struct{}

// weztermKeys are the bytes a terminal receives for the named keys.
var weztermKeys = map[string]string{
	"return": "\r", "escape": "\x1b", "tab": "\t", "space": " ", "up": "\x1b[A", "down": "\x1b[B",
}

// defaultWeztermBin returns wezterm from PATH, else the macOS app bundle's.
func defaultWeztermBin() string {
	if path, err := exec.LookPath("wezterm"); err == nil {
		return path
	}
	if weztermBundledCLI != "" {
		if info, err := os.Stat(weztermBundledCLI); err == nil && !info.IsDir() {
			return weztermBundledCLI
		}
	}
	return "wezterm"
}

// weztermPane returns the ID of the WezTerm pane with the target's tty, or
// false when WezTerm does not answer or shows no such pane.
func (c *Controller) weztermPane(ctx context.Context, t target) (string, bool) {
	out, err := c.output(ctx, commandTimeout, c.weztermBin(), "cli", "list", "--format", "json")
	if err != nil {
		return "", false
	}
	var panes []struct {
		PaneID  int    `json:"pane_id"`
		TTYName string `json:"tty_name"`
	}
	if err := json.Unmarshal(out, &panes); err != nil {
		return "", false
	}
	for _, p := range panes {
		if t.tty != "" && p.TTYName == t.tty {
			return strconv.Itoa(p.PaneID), true
		}
	}
	return "", false
}

// weztermSend sends bytes to a pane as typed input, not as a paste. --
// keeps text starting with "-" from reading as a flag.
func (c *Controller) weztermSend(ctx context.Context, pane, data string) error {
	if _, err := c.output(ctx, commandTimeout, c.weztermBin(),
		"cli", "send-text", "--pane-id", pane, "--no-paste", "--", data); err != nil {
		return fmt.Errorf("terminal: wezterm: %w", err)
	}
	return nil
}

func (weztermAdapter) focus(ctx context.Context, c *Controller, t target) error {
	pane, found := c.weztermPane(ctx, t)
	if found {
		if _, err := c.output(ctx, commandTimeout, c.weztermBin(), "cli", "activate-pane", "--pane-id", pane); err != nil {
			return fmt.Errorf("terminal: wezterm: %w", err)
		}
	}
	if c.macOS {
		// activate-pane picks the pane inside WezTerm; open brings WezTerm
		// itself forward.
		return c.command(ctx, "open", "-a", "WezTerm")
	}
	if !found {
		return ErrNoTerminal
	}
	return nil
}

func (weztermAdapter) sendText(ctx context.Context, c *Controller, t target, text string) error {
	if pane, found := c.weztermPane(ctx, t); found {
		return c.weztermSend(ctx, pane, text+"\n")
	}
	if !c.macOS {
		return ErrNoTerminal
	}
	return genericAdapter{}.sendText(ctx, c, t, text)
}

func (weztermAdapter) sendKey(ctx context.Context, c *Controller, t target, key string) error {
	if pane, found := c.weztermPane(ctx, t); found {
		data, ok := weztermKeys[key]
		if !ok {
			data = key
		}
		return c.weztermSend(ctx, pane, data)
	}
	if !c.macOS {
		return ErrNoTerminal
	}
	return genericAdapter{}.sendKey(ctx, c, t, key)
}
