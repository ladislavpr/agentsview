package terminal

import (
	"context"
	"fmt"
)

// terminalAppAdapter drives macOS Terminal through AppleScript, finding the
// tab by its tty. Terminal cannot type into a background tab, so text and
// keys go through System Events once the tab is in front. It cannot raise a
// window without activating Terminal either.
type terminalAppAdapter struct{}

// terminalAppFocusScript selects the tab with the tty and brings its window
// to the front. It breaks out of its loops with a flag rather than return,
// which would end a script composed with withFocusDelay before its action.
func terminalAppFocusScript(tty string) string {
	return fmt.Sprintf(`tell application "Terminal"
  activate
  set found to false
  repeat with aWindow in windows
    repeat with aTab in tabs of aWindow
      if tty of aTab is "%s" then
        set selected tab of aWindow to aTab
        set index of aWindow to 1
        set found to true
        exit repeat
      end if
    end repeat
    if found then exit repeat
  end repeat
end tell`, escapeForAppleScript(tty))
}

func (terminalAppAdapter) focus(ctx context.Context, c *Controller, t target) error {
	_, err := c.osascript(ctx, terminalAppFocusScript(t.tty))
	return err
}

func (terminalAppAdapter) sendText(ctx context.Context, c *Controller, t target, text string) error {
	script := withFocusDelay(terminalAppFocusScript(t.tty), systemEventsScript("Terminal", typeTextAction(text)))
	_, err := c.osascript(ctx, script)
	return err
}

func (terminalAppAdapter) sendKey(ctx context.Context, c *Controller, t target, key string) error {
	script := withFocusDelay(terminalAppFocusScript(t.tty), systemEventsScript("Terminal", systemEventsKey(key)))
	_, err := c.osascript(ctx, script)
	return err
}
