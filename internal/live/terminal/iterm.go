package terminal

import (
	"context"
	"fmt"
)

// itermAdapter drives iTerm2 through AppleScript, finding the session by
// its tty.
type itermAdapter struct{}

// itermFocusScript selects the session's window, tab and session and
// activates iTerm. It breaks out of its loops with a flag rather than
// return, which would end a script composed with withFocusDelay before
// its action.
func itermFocusScript(tty string) string {
	return fmt.Sprintf(`tell application "iTerm"
  activate
  set found to false
  repeat with aWindow in windows
    repeat with aTab in tabs of aWindow
      repeat with aSession in sessions of aTab
        if tty of aSession is "%s" then
          select aWindow
          select aTab
          select aSession
          set found to true
          exit repeat
        end if
      end repeat
      if found then exit repeat
    end repeat
    if found then exit repeat
  end repeat
end tell`, escapeForAppleScript(tty))
}

// itermRaiseScript is the focus script without activate: select puts the
// window right behind the active app while iTerm stays in the background.
// It prints "true" when it raised the window. It never launches iTerm, and
// does nothing while iTerm is the active app: a focus has just activated
// it, and a raise arriving after it must not put another window in front.
func itermRaiseScript(tty string) string {
	return fmt.Sprintf(`if application id "com.googlecode.iterm2" is not running then return false
tell application "iTerm"
  if frontmost then return false
  repeat with aWindow in windows
    repeat with aTab in tabs of aWindow
      repeat with aSession in sessions of aTab
        if tty of aSession is "%s" then
          if miniaturized of aWindow or not (visible of aWindow) then return false
          select aTab
          select aSession
          select aWindow
          return true
        end if
      end repeat
    end repeat
  end repeat
  return false
end tell`, escapeForAppleScript(tty))
}

// itermWriteScript runs commands in the session with the tty, without
// focusing it.
func itermWriteScript(tty, commands string) string {
	return fmt.Sprintf(`tell application "iTerm"
  repeat with aWindow in windows
    repeat with aTab in tabs of aWindow
      repeat with aSession in sessions of aTab
        if tty of aSession is "%s" then
          tell aSession
            %s
          end tell
          return
        end if
      end repeat
    end repeat
  end repeat
end tell`, escapeForAppleScript(tty), commands)
}

func (itermAdapter) focus(ctx context.Context, c *Controller, t target) error {
	_, err := c.osascript(ctx, itermFocusScript(t.tty))
	return err
}

func (itermAdapter) raise(ctx context.Context, c *Controller, t target) (bool, error) {
	out, err := c.osascript(ctx, itermRaiseScript(t.tty))
	return out == "true", err
}

func (itermAdapter) sendText(ctx context.Context, c *Controller, t target, text string) error {
	// The text, then Enter on its own after a pause: in one burst it reads
	// as a paste, and Enter would only add a newline to the prompt.
	commands := fmt.Sprintf("write text \"%s\" newline NO\n            delay %s\n            write text \"\"",
		escapeForAppleScript(text), submitDelay)
	_, err := c.osascript(ctx, itermWriteScript(t.tty, commands))
	return err
}

func (itermAdapter) sendKey(ctx context.Context, c *Controller, t target, key string) error {
	// Return, Escape, letters and digits are written to the session
	// without focusing it; other keys need the window in front and System
	// Events.
	var write string
	switch {
	case key == "return":
		write = `write text ""`
	case key == "escape":
		write = `write text (ASCII character 27) newline NO`
	case len(key) == 1:
		write = fmt.Sprintf(`write text "%s" newline NO`, escapeForAppleScript(key))
	}
	if write != "" {
		_, err := c.osascript(ctx, itermWriteScript(t.tty, write))
		return err
	}
	script := withFocusDelay(itermFocusScript(t.tty), systemEventsScript("iTerm2", systemEventsKey(key)))
	_, err := c.osascript(ctx, script)
	return err
}

// itermOpenTabScript opens a tab in iTerm's front window, or a window when
// none is open, and types command into its shell.
func itermOpenTabScript(command string) string {
	return fmt.Sprintf(`tell application "iTerm"
  activate
  if (count of windows) is 0 then
    set newWindow to (create window with default profile)
    tell current session of newWindow
      write text "%[1]s"
    end tell
  else
    tell current window
      set newTab to (create tab with default profile)
      tell current session of newTab
        write text "%[1]s"
      end tell
    end tell
  end if
end tell`, escapeForAppleScript(command))
}

// itermCloseScript closes the session with the tty and prints "closed", or
// "notfound". It never launches iTerm.
func itermCloseScript(tty string) string {
	return fmt.Sprintf(`if application id "com.googlecode.iterm2" is not running then return "notfound"
tell application "iTerm"
  repeat with aWindow in windows
    repeat with aTab in tabs of aWindow
      repeat with aSession in sessions of aTab
        if tty of aSession is "%s" then
          close aSession
          return "closed"
        end if
      end repeat
    end repeat
  end repeat
end tell
return "notfound"`, escapeForAppleScript(tty))
}

func (itermAdapter) openTab(ctx context.Context, c *Controller, command string) error {
	_, err := c.osascript(ctx, itermOpenTabScript(command))
	return err
}

func (itermAdapter) closeTab(ctx context.Context, c *Controller, tty string) (bool, error) {
	out, err := c.osascript(ctx, itermCloseScript(tty))
	return out == "closed", err
}
