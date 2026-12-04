// Package live discovers the Claude Code sessions running on this machine
// and reports what each one is doing.
//
// A Scanner takes one snapshot: the process tree (ps), the working
// directories of the claude processes (lsof), Claude Code's session registry
// (<claude dir>/sessions/<pid>.json) and the head and tail of each session's
// transcript. A Monitor scans on demand and tells subscribers when the
// snapshot changes. Nothing here writes to the Claude directory.
package live

import (
	"context"
	"time"

	"go.kenn.io/agentsview/internal/live/work"
)

// Status is what a live session is doing.
type Status string

const (
	StatusWorking  Status = "working"
	StatusIdle     Status = "idle"
	StatusWaiting  Status = "waiting"
	StatusErrored  Status = "errored"
	StatusFinished Status = "finished"
)

// Session is one running Claude Code session.
type Session struct {
	ID                 string   `json:"id" doc:"Claude Code session ID, or pid-<pid> when the session has none yet"`
	PID                int      `json:"pid" doc:"Process ID of the claude process"`
	Cwd                string   `json:"cwd" doc:"Working directory of the claude process"`
	Project            string   `json:"project" doc:"Last path segment of the working directory"`
	Branch             string   `json:"branch,omitempty" doc:"Git branch recorded in the transcript"`
	Status             Status   `json:"status" enum:"working,idle,waiting,errored,finished"`
	StatusFromRegistry bool     `json:"status_from_registry" doc:"True when Claude Code's session registry reported the status"`
	LastActivity       string   `json:"last_activity,omitempty" doc:"Transcript modification time (RFC 3339)"`
	StartedAt          string   `json:"started_at,omitempty" doc:"First timestamp in the transcript"`
	Title              string   `json:"title,omitempty" doc:"The /rename title, else Claude Code's AI title, else the first prompt"`
	Preview            Preview  `json:"preview"`
	PendingToolUse     bool     `json:"pending_tool_use" doc:"The last assistant turn requested a tool whose result has not arrived"`
	TranscriptPath     string   `json:"transcript_path,omitempty" doc:"Path of the session's JSONL transcript"`
	Stale              bool     `json:"stale" doc:"The transcript has not changed for the stale threshold"`
	Orphaned           bool     `json:"orphaned" doc:"No terminal shows the session: a detached tmux session or a closed terminal"`
	Terminal           Terminal `json:"terminal"`
	// Work is set by a Monitor tracking work, once the session's work was
	// read; sources leave it nil.
	Work *work.SessionWork `json:"work,omitempty" doc:"What the session works on: repos, uncommitted changes, unpushed branches and pull requests. Absent until it was read, which happens only while someone watches the live sessions."`
	// WorkReadAt is when the read of Work started; a next action on a pull
	// request refuses work read too long ago. Not part of the API.
	WorkReadAt time.Time `json:"-"`
}

// Preview summarizes the end of a session's conversation.
type Preview struct {
	LastUserMessage   string    `json:"last_user_message,omitempty"`
	LastAssistantText string    `json:"last_assistant_text,omitempty"`
	AssistantIsNewer  bool      `json:"assistant_is_newer" doc:"The assistant text came after the last user message"`
	LastTools         []ToolUse `json:"last_tools" doc:"Tool calls of the last assistant turn"`
	MessageCount      int       `json:"message_count" doc:"Messages in the transcript tail since the last /clear"`
}

// ToolUse is one tool call in a preview.
type ToolUse struct {
	Name        string   `json:"name"`
	Input       string   `json:"input,omitempty" doc:"Short summary of the tool input"`
	Description string   `json:"description,omitempty"`
	Warnings    []string `json:"warnings" doc:"Risky patterns in a Bash command"`
}

// TerminalAppBuiltin is the terminal app ID of the server's own built-in
// terminals (internal/live/pty).
const TerminalAppBuiltin = "builtin"

// Terminal tells where a session shows.
type Terminal struct {
	App     string    `json:"app" doc:"Terminal app ID: builtin, iterm, terminal-app, ghostty, kitty, wezterm, alacritty, warp, cmux or unknown"`
	AppName string    `json:"app_name" doc:"Display name of the terminal app"`
	ID      string    `json:"id,omitempty" doc:"Built-in terminal ID, when app is builtin"`
	TTY     string    `json:"tty,omitempty" doc:"TTY of the terminal tab (the tmux client's in tmux)"`
	Tmux    *TmuxPane `json:"tmux,omitempty"`
	HostApp string    `json:"host_app,omitempty" doc:"App bundle a session outside any known terminal runs in, such as an editor"`
}

// TmuxPane locates a session inside tmux.
type TmuxPane struct {
	Session string `json:"session"`
	Window  int    `json:"window"`
	Pane    int    `json:"pane"`
}

// Snapshot is the set of live sessions at one moment.
type Snapshot struct {
	Sessions  []Session `json:"sessions"`
	ScannedAt time.Time `json:"scanned_at"`
}

// Source takes snapshots.
type Source interface {
	Scan(ctx context.Context) (Snapshot, error)
}
