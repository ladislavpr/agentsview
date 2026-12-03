//go:build windows

package pty

import "context"

// Supported reports whether this platform runs built-in terminals: not
// Windows, which has no Unix ptys.
const Supported = false

func startProcess(context.Context, []string, string, []string, int, int) (process, error) {
	return nil, ErrUnsupported
}
