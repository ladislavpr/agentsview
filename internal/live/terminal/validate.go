package terminal

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// namedKeys are the keys besides single letters and digits that SendKey
// presses.
var namedKeys = map[string]bool{
	"return": true, "escape": true, "up": true, "down": true, "tab": true, "space": true,
}

// ValidKey reports whether key may be sent to a terminal: a named key
// (return, escape, up, down, tab, space) or one ASCII letter or digit.
// Anything else would reach a script as arbitrary text.
func ValidKey(key string) bool {
	if namedKeys[key] {
		return true
	}
	if len(key) != 1 {
		return false
	}
	c := key[0]
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// replyText returns the text SendText types: text without one trailing
// newline, which the Enter pressed after it replaces. It reports false for
// empty text, invalid UTF-8, or any other control character: a control
// character would act on the terminal (Ctrl-C, Escape) instead of being
// typed.
func replyText(text string) (string, bool) {
	text = strings.TrimSuffix(text, "\n")
	text = strings.TrimSuffix(text, "\r")
	if text == "" || !utf8.ValidString(text) {
		return "", false
	}
	if strings.IndexFunc(text, unicode.IsControl) >= 0 {
		return "", false
	}
	return text, true
}
