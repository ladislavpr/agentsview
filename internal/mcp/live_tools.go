package mcp

import (
	"context"
	"errors"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"go.kenn.io/agentsview/internal/service"
)

// Live tool names: the Claude Code sessions running on this machine.
const (
	ToolListLiveSessions = "list_live_sessions"
	ToolIsLive           = "is_live"
	ToolFocusSession     = "focus_session"
	ToolResumeSession    = "resume_session"
)

// addLiveTools advertises the tools that list, focus and resume this
// machine's Claude Code sessions. The daemon builds every command they
// run; a resume waits for the user to allow it in the app.
func addLiveTools(s *mcp.Server, t *toolset) {
	closedWorld, openWorld, nonDestructive := false, true, false
	readOnly := func(title string) *mcp.ToolAnnotations {
		return &mcp.ToolAnnotations{
			Title: title, ReadOnlyHint: true, DestructiveHint: &nonDestructive,
			IdempotentHint: true, OpenWorldHint: &closedWorld,
		}
	}
	// The acting tools change what is on the user's screen, and a resume
	// starts a process, so a client should ask.
	acts := func(title string, idempotent bool) *mcp.ToolAnnotations {
		return &mcp.ToolAnnotations{
			Title: title, DestructiveHint: &nonDestructive,
			IdempotentHint: idempotent, OpenWorldHint: &openWorld,
		}
	}
	mcp.AddTool(s, &mcp.Tool{
		Name: ToolListLiveSessions,
		Description: "List the Claude Code sessions running on this machine now: id, status (working, waiting, " +
			"idle, errored, finished), title, project, branch, folder, last activity, terminal, PRs. Use " +
			ToolSearchSessions + " or " + ToolListSessions + " to find past sessions.",
		Annotations: readOnly("List live sessions"),
	}, t.listLiveSessions)
	mcp.AddTool(s, &mcp.Tool{
		Name: ToolIsLive,
		Description: "Whether a Claude Code session (by id, e.g. one found with " + ToolSearchSessions +
			") is running on this machine now, with its status if it is.",
		Annotations: readOnly("Is a session live"),
	}, t.isLive)
	mcp.AddTool(s, &mcp.Tool{
		Name:        ToolFocusSession,
		Description: "Bring the terminal of a running Claude Code session to the front.",
		Annotations: acts("Focus a session's terminal", true),
	}, t.focusSession)
	mcp.AddTool(s, &mcp.Tool{
		Name: ToolResumeSession,
		Description: "Resume a past Claude Code session (claude --resume) in a new terminal, in the folder it ran " +
			"in, in the terminal the user chose in agentsview's Live settings. Refused for a session that is " +
			"running: focus it instead. Unless the user turned it off, the agentsview app asks them to allow it " +
			"first; the call waits for their answer (up to 60 seconds). One resume every 5 seconds, 3 every 10 " +
			"minutes; after the user declines one, agents wait (1 minute, doubling). Refusals end in a [code].",
		Annotations: acts("Resume a past session", false),
	}, t.resumeSession)
}

type liveSessionIn struct {
	SessionID string `json:"session_id" jsonschema:"The Claude Code session id (a UUID)."`
}

type liveSessionOut struct {
	ID           string   `json:"id" jsonschema:"Claude Code session id, or pid-<pid> when the session has none yet."`
	Status       string   `json:"status" jsonschema:"working, waiting, idle, errored or finished."`
	Title        string   `json:"title,omitempty"`
	Project      string   `json:"project" jsonschema:"Last segment of the session's folder."`
	Folder       string   `json:"folder"`
	Branch       string   `json:"branch,omitempty"`
	LastActivity string   `json:"last_activity,omitempty" jsonschema:"When the transcript last changed (RFC 3339)."`
	Stale        bool     `json:"stale" jsonschema:"The transcript has not changed for a while."`
	Terminal     string   `json:"terminal,omitempty" jsonschema:"The terminal app the session runs in."`
	PRs          []string `json:"prs,omitempty" jsonschema:"Pull request URLs of the session's work, known while the agentsview app shows the live sessions."`
}

type listLiveSessionsOut struct {
	Sessions []liveSessionOut `json:"sessions"`
}

type isLiveOut struct {
	Live    bool            `json:"live"`
	Session *liveSessionOut `json:"session,omitempty"`
}

type focusSessionOut struct {
	Focused bool   `json:"focused"`
	Note    string `json:"note,omitempty"`
}

type resumeSessionOut struct {
	Terminal   string `json:"terminal" jsonschema:"Where the session resumed: builtin (agentsview's built-in terminal), iterm, terminal-app or tmux."`
	TerminalID string `json:"terminal_id,omitempty" jsonschema:"The built-in terminal's id, when it resumed in one."`
	Folder     string `json:"folder" jsonschema:"Folder the session resumed in."`
}

// builtinFocusNote tells the agent where a session in a built-in terminal
// is: focus raises no window for it.
const builtinFocusNote = "The session runs in a built-in terminal of the agentsview app: the user sees it there."

func (t *toolset) liveService() (service.LiveService, error) {
	ls, ok := t.svc.(service.LiveService)
	if !ok {
		return nil, errors.New("live sessions are not available from this backend")
	}
	return ls, nil
}

func (t *toolset) liveSessions(ctx context.Context) ([]liveSessionOut, error) {
	ls, err := t.liveService()
	if err != nil {
		return nil, err
	}
	sessions, err := ls.LiveSessions(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]liveSessionOut, 0, len(sessions))
	for _, s := range sessions {
		out = append(out, liveSessionOut{
			ID: s.ID, Status: s.Status, Title: s.Title, Project: s.Project, Folder: s.Cwd, Branch: s.Branch,
			LastActivity: s.LastActivity, Stale: s.Stale, Terminal: s.Terminal, PRs: s.PRs,
		})
	}
	return out, nil
}

func (t *toolset) listLiveSessions(
	ctx context.Context, _ *mcp.CallToolRequest, _ struct{},
) (*mcp.CallToolResult, listLiveSessionsOut, error) {
	sessions, err := t.liveSessions(ctx)
	if err != nil {
		return nil, listLiveSessionsOut{}, err
	}
	return nil, listLiveSessionsOut{Sessions: sessions}, nil
}

// liveSessionID is the session_id argument, lowercase like Claude Code's
// ids.
func liveSessionID(in liveSessionIn) (string, error) {
	id := strings.ToLower(strings.TrimSpace(in.SessionID))
	if id == "" {
		return "", errors.New("session_id is required")
	}
	return id, nil
}

func (t *toolset) isLive(
	ctx context.Context, _ *mcp.CallToolRequest, in liveSessionIn,
) (*mcp.CallToolResult, isLiveOut, error) {
	id, err := liveSessionID(in)
	if err != nil {
		return nil, isLiveOut{}, err
	}
	sessions, err := t.liveSessions(ctx)
	if err != nil {
		return nil, isLiveOut{}, err
	}
	for _, s := range sessions {
		if s.ID == id {
			return nil, isLiveOut{Live: true, Session: &s}, nil
		}
	}
	return nil, isLiveOut{}, nil
}

func (t *toolset) focusSession(
	ctx context.Context, _ *mcp.CallToolRequest, in liveSessionIn,
) (*mcp.CallToolResult, focusSessionOut, error) {
	id, err := liveSessionID(in)
	if err != nil {
		return nil, focusSessionOut{}, err
	}
	ls, err := t.liveService()
	if err != nil {
		return nil, focusSessionOut{}, err
	}
	focused, err := ls.FocusLiveSession(ctx, id)
	if err != nil {
		return nil, focusSessionOut{}, err
	}
	out := focusSessionOut{Focused: true}
	if focused.BuiltinTerminal != "" {
		out.Note = builtinFocusNote
	}
	return nil, out, nil
}

func (t *toolset) resumeSession(
	ctx context.Context, _ *mcp.CallToolRequest, in liveSessionIn,
) (*mcp.CallToolResult, resumeSessionOut, error) {
	id, err := liveSessionID(in)
	if err != nil {
		return nil, resumeSessionOut{}, err
	}
	ls, err := t.liveService()
	if err != nil {
		return nil, resumeSessionOut{}, err
	}
	resumed, err := ls.ResumeLiveSession(ctx, id)
	if err != nil {
		return nil, resumeSessionOut{}, err
	}
	return nil, resumeSessionOut{Terminal: resumed.Terminal, TerminalID: resumed.TerminalID, Folder: resumed.Cwd}, nil
}
