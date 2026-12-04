package service

import "context"

// LiveAgentAPIVersion is the first daemon API that resumes sessions for
// agents once the user allows it.
const LiveAgentAPIVersion = 49

// LiveCapability is implemented by services that reach the Claude Code
// sessions running on this machine. MCP registers the live tools only when
// true.
type LiveCapability interface {
	SupportsLive(ctx context.Context) bool
}

// LiveService lists, focuses and resumes this machine's Claude Code
// sessions through the local daemon.
type LiveService interface {
	LiveSessions(ctx context.Context) ([]LiveSession, error)
	FocusLiveSession(ctx context.Context, id string) (*LiveFocus, error)
	// ResumeLiveSession waits while the user is asked to allow the resume.
	ResumeLiveSession(ctx context.Context, id string) (*LiveResume, error)
}

// SupportsLive reports whether svc can serve the live tools.
func SupportsLive(ctx context.Context, svc SessionService) bool {
	capability, ok := svc.(LiveCapability)
	if !ok || !capability.SupportsLive(ctx) {
		return false
	}
	_, ok = svc.(LiveService)
	return ok
}

// LiveSession is a running Claude Code session.
type LiveSession struct {
	ID           string
	Status       string
	Title        string
	Project      string
	Cwd          string
	Branch       string
	LastActivity string
	Stale        bool
	Terminal     string
	PRs          []string
}

// LiveFocus is the outcome of focusing a session's terminal.
type LiveFocus struct {
	// BuiltinTerminal is the app's built-in terminal the session runs in,
	// when it runs in one: no window was raised.
	BuiltinTerminal string
}

// LiveResume is where a session resumed.
type LiveResume struct {
	Terminal   string
	TerminalID string
	Cwd        string
}
