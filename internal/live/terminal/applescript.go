package terminal

import (
	"fmt"
	"strings"
)

// focusDelay is how long a script waits after bringing a terminal to the
// front before it types into it, in seconds as AppleScript's delay takes.
const focusDelay = "0.2"

// submitDelay is the pause between typing a reply and pressing Enter, in
// AppleScript seconds (submitPause is the same pause for tmux).
const submitDelay = "0.3"

var appleScriptEscaper = strings.NewReplacer(
	`\`, `\\`,
	`"`, `\"`,
	"\n", `\n`,
	"\r", `\r`,
	"\t", `\t`,
)

// escapeForAppleScript escapes s for an AppleScript double-quoted string
// literal, without the outer quotes. Every value a script is built from
// passes through it.
func escapeForAppleScript(s string) string {
	return appleScriptEscaper.Replace(s)
}

// systemEventsKey is the System Events command that presses key, a key that
// ValidKey accepted.
func systemEventsKey(key string) string {
	switch key {
	case "return":
		return "keystroke return"
	case "escape":
		return "key code 53"
	case "up":
		return "key code 126"
	case "down":
		return "key code 125"
	case "tab":
		return "key code 48"
	case "space":
		return `keystroke " "`
	default:
		return fmt.Sprintf(`keystroke "%s"`, escapeForAppleScript(key))
	}
}

// systemEventsScript runs action against an app's process through System
// Events, which types into whatever window of the app is in front.
func systemEventsScript(processName, action string) string {
	return fmt.Sprintf(`tell application "System Events"
  tell process "%s"
    %s
  end tell
end tell`, escapeForAppleScript(processName), action)
}

// withFocusDelay runs focusScript, waits for the window to come forward,
// then runs actionScript.
func withFocusDelay(focusScript, actionScript string) string {
	return focusScript + "\ndelay " + focusDelay + "\n" + actionScript
}

// activateScript brings an app to the front.
func activateScript(appName string) string {
	return fmt.Sprintf(`tell application "%s" to activate`, escapeForAppleScript(appName))
}

// typeTextAction types text, then presses Return.
func typeTextAction(text string) string {
	return fmt.Sprintf("keystroke \"%s\"\n    keystroke return", escapeForAppleScript(text))
}
