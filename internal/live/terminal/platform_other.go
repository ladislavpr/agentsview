//go:build !darwin

package terminal

// isMacOS is false: AppleScript terminals report ErrUnsupported, and kitty
// and WezTerm work through their CLIs only.
const isMacOS = false

const weztermBundledCLI = ""

func defaultCmuxSessionFile() string { return "" }
