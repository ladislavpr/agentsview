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

// terminalAppOpenTabScript runs command in a new tab of Terminal's front
// window ("do script … in front window"), or in a new window when none is
// open ("in front window" fails then).
func terminalAppOpenTabScript(command string) string {
	return fmt.Sprintf(`tell application "Terminal"
  activate
  if (count of windows) > 0 then
    do script "%[1]s" in front window
  else
    do script "%[1]s"
  end if
end tell`, escapeForAppleScript(command))
}

// terminalAppCloseScript closes the tab with the tty. It prints "closed",
// "notfound" having closed nothing, or "leftopen" when the tab is still
// there afterwards: Terminal's "Ask before closing" setting put up a sheet
// that waits for the user, or the tab did not close in time.
//
// A window holding only that tab is closed by reference, which nothing
// else can intercept. Terminal's dictionary cannot close one tab of
// several, so then the tab is selected and Cmd-W pressed through System
// Events. The keystroke goes to whatever app is in front, so it is sent
// only once, right before it, Terminal is in front with that tab
// selected; a user switching apps in the instant between that check and
// the keystroke remains a race this cannot close.
func terminalAppCloseScript(tty string) string {
	safeTTY := escapeForAppleScript(tty)
	return fmt.Sprintf(`if application "Terminal" is not running then return "notfound"
tell application "Terminal"
  set targetWindow to missing value
  repeat with aWindow in windows
    repeat with aTab in tabs of aWindow
      if tty of aTab is "%[1]s" then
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
  delay %[2]s
  tell application "System Events"
    if not (frontmost of process "Terminal") then return "notfound"
  end tell
  tell application "Terminal"
    if tty of selected tab of front window is not "%[1]s" then return "notfound"
  end tell
  %[3]s
end if
delay %[2]s
tell application "Terminal"
  repeat with aWindow in windows
    repeat with aTab in tabs of aWindow
      if tty of aTab is "%[1]s" then return "leftopen"
    end repeat
  end repeat
end tell
return "closed"`, safeTTY, focusDelay, systemEventsScript("Terminal", `keystroke "w" using command down`))
}

func (terminalAppAdapter) openTab(ctx context.Context, c *Controller, command string) error {
	_, err := c.osascript(ctx, terminalAppOpenTabScript(command))
	return err
}

func (terminalAppAdapter) closeTab(ctx context.Context, c *Controller, tty string) (bool, error) {
	out, err := c.osascript(ctx, terminalAppCloseScript(tty))
	return out == "closed", err
}
