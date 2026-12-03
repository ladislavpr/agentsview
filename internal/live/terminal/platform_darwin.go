//go:build darwin

package terminal

import (
	"os"
	"path/filepath"
)

// isMacOS enables the AppleScript adapters and open(1).
const isMacOS = true

// weztermBundledCLI is used when wezterm is not on PATH.
const weztermBundledCLI = "/Applications/WezTerm.app/Contents/MacOS/wezterm"

// defaultCmuxSessionFile is where cmux records its windows, workspaces and
// terminal panels with their ttys.
func defaultCmuxSessionFile() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "Library", "Application Support", "cmux", "session-com.cmuxterm.app.json")
}
