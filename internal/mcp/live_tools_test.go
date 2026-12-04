package mcp

import (
	"context"
	"encoding/json/v2"
	"errors"
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/dbtest"
	"go.kenn.io/agentsview/internal/service"
)

const liveToolID = "aaaaaaaa-0000-4000-8000-000000000001"

var liveToolNames = []string{ToolListLiveSessions, ToolIsLive, ToolFocusSession, ToolResumeSession}

// fakeLive serves the live calls over a test archive and records the IDs
// it was asked about.
type fakeLive struct {
	service.SessionService
	sessions []service.LiveSession
	focus    service.LiveFocus
	err      error
	asked    []string
	// supportsCtx is the context the server asked SupportsLive with.
	supportsCtx context.Context
}

func (f *fakeLive) SupportsLive(ctx context.Context) bool {
	f.supportsCtx = ctx
	return true
}

func (f *fakeLive) LiveSessions(context.Context) ([]service.LiveSession, error) {
	return f.sessions, f.err
}

func (f *fakeLive) FocusLiveSession(_ context.Context, id string) (*service.LiveFocus, error) {
	f.asked = append(f.asked, "focus "+id)
	if f.err != nil {
		return nil, f.err
	}
	return &f.focus, nil
}

func (f *fakeLive) ResumeLiveSession(_ context.Context, id string) (*service.LiveResume, error) {
	f.asked = append(f.asked, "resume "+id)
	if f.err != nil {
		return nil, f.err
	}
	return &service.LiveResume{Terminal: "builtin", TerminalID: "t9", Cwd: "/work/app"}, nil
}

func liveToolsClient(t *testing.T, svc service.SessionService, profile Profile) *mcp.ClientSession {
	t.Helper()
	st, ct := newInMemoryPair(t, newServer(t.Context(), ServeOptions{Service: svc, Profile: profile}))
	t.Cleanup(func() {
		require.NoError(t, ct.Close())
		require.NoError(t, st.Wait())
	})
	return ct
}

func toolsByName(t *testing.T, ct *mcp.ClientSession) map[string]*mcp.Tool {
	t.Helper()
	list, err := ct.ListTools(t.Context(), nil)
	require.NoError(t, err)
	tools := map[string]*mcp.Tool{}
	for _, tool := range list.Tools {
		tools[tool.Name] = tool
	}
	return tools
}

func TestLiveToolsAreAdvertisedOnlyWithLiveSessions(t *testing.T) {
	direct := service.NewDirectBackend(dbtest.OpenTestDB(t), nil)
	for _, tt := range []struct {
		name    string
		svc     service.SessionService
		profile Profile
		want    bool
	}{
		{"a daemon on this machine", &fakeLive{SessionService: direct}, ProfileFull, true},
		{"the memory profile", &fakeLive{SessionService: direct}, ProfileMemory, false},
		{"an archive without live sessions", direct, ProfileFull, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tools := toolsByName(t, liveToolsClient(t, tt.svc, tt.profile))
			for _, name := range liveToolNames {
				assert.Equal(t, tt.want, tools[name] != nil, name)
			}
		})
	}
}

func TestLiveToolAnnotationsAndSchemas(t *testing.T) {
	direct := service.NewDirectBackend(dbtest.OpenTestDB(t), nil)
	tools := toolsByName(t, liveToolsClient(t, &fakeLive{SessionService: direct}, ProfileFull))
	for _, tt := range []struct {
		name                            string
		title                           string
		readOnly, idempotent, openWorld bool
		takesID                         bool
	}{
		{ToolListLiveSessions, "List live sessions", true, true, false, false},
		{ToolIsLive, "Is a session live", true, true, false, true},
		{ToolFocusSession, "Focus a session's terminal", false, true, true, true},
		{ToolResumeSession, "Resume a past session", false, false, true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tool := tools[tt.name]
			require.NotNil(t, tool)
			a := tool.Annotations
			require.NotNil(t, a)
			require.NotNil(t, a.DestructiveHint)
			require.NotNil(t, a.OpenWorldHint)
			assert.Equal(t, tt.title, a.Title)
			assert.Equal(t, tt.readOnly, a.ReadOnlyHint)
			assert.False(t, *a.DestructiveHint, "no live tool destroys anything")
			assert.Equal(t, tt.idempotent, a.IdempotentHint)
			assert.Equal(t, tt.openWorld, *a.OpenWorldHint, "acting tools are open-world so clients ask")

			raw, err := json.Marshal(tool.InputSchema)
			require.NoError(t, err)
			var schema struct {
				Properties map[string]any `json:"properties"`
				Required   []string       `json:"required"`
			}
			require.NoError(t, json.Unmarshal(raw, &schema))
			if tt.takesID {
				assert.Equal(t, []string{"session_id"}, schema.Required)
				assert.Contains(t, schema.Properties, "session_id")
			} else {
				assert.Empty(t, schema.Properties)
			}
		})
	}
	assert.Contains(t, tools[ToolResumeSession].Description, "60 seconds")
}

func callLive(t *testing.T, ct *mcp.ClientSession, name string, args map[string]any) (map[string]any, *mcp.CallToolResult) {
	t.Helper()
	res, err := ct.CallTool(t.Context(), callParams(name, args))
	require.NoError(t, err)
	if res.IsError {
		return nil, res
	}
	raw, err := json.Marshal(res.StructuredContent)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))
	return out, res
}

func TestLiveTools(t *testing.T) {
	direct := service.NewDirectBackend(dbtest.OpenTestDB(t), nil)
	live := &fakeLive{SessionService: direct, sessions: []service.LiveSession{{
		ID: liveToolID, Status: "waiting", Title: "Dark mode", Project: "app", Cwd: "/work/app",
		Terminal: "iTerm2", PRs: []string{"https://example.com/o/r/pull/1"},
	}}}
	ct := liveToolsClient(t, live, ProfileFull)

	out, _ := callLive(t, ct, ToolListLiveSessions, map[string]any{})
	assert.Equal(t, map[string]any{"sessions": []any{map[string]any{
		"id": liveToolID, "status": "waiting", "title": "Dark mode", "project": "app", "folder": "/work/app",
		"stale": false, "terminal": "iTerm2", "prs": []any{"https://example.com/o/r/pull/1"},
	}}}, out)

	out, _ = callLive(t, ct, ToolIsLive, map[string]any{"session_id": "  " + "AAAAAAAA-0000-4000-8000-000000000001 "})
	assert.Equal(t, true, out["live"], "IDs are matched as Claude Code writes them: lowercase")
	assert.Equal(t, liveToolID, out["session"].(map[string]any)["id"])
	out, _ = callLive(t, ct, ToolIsLive, map[string]any{"session_id": "bbbbbbbb-0000-4000-8000-000000000002"})
	assert.Equal(t, map[string]any{"live": false}, out)

	out, _ = callLive(t, ct, ToolFocusSession, map[string]any{"session_id": liveToolID})
	assert.Equal(t, map[string]any{"focused": true}, out)
	live.focus.BuiltinTerminal = "t1"
	out, _ = callLive(t, ct, ToolFocusSession, map[string]any{"session_id": liveToolID})
	assert.Equal(t, builtinFocusNote, out["note"], "focus raises no window for a built-in terminal")

	out, _ = callLive(t, ct, ToolResumeSession, map[string]any{"session_id": " " + "AAAAAAAA-0000-4000-8000-000000000001"})
	assert.Equal(t, map[string]any{"terminal": "builtin", "terminal_id": "t9", "folder": "/work/app"}, out)
	assert.Equal(t, []string{"focus " + liveToolID, "focus " + liveToolID, "resume " + liveToolID}, live.asked)

	_, res := callLive(t, ct, ToolResumeSession, map[string]any{"session_id": "  "})
	require.True(t, res.IsError)
	assert.Len(t, live.asked, 3, "an empty ID reaches no daemon")
}

func TestLiveToolsReportTheDaemonsReason(t *testing.T) {
	direct := service.NewDirectBackend(dbtest.OpenTestDB(t), nil)
	reason := "the user declined this resume in the app"
	ct := liveToolsClient(t, &fakeLive{SessionService: direct, err: errors.New(reason)}, ProfileFull)
	for _, name := range liveToolNames {
		args := map[string]any{"session_id": liveToolID}
		if name == ToolListLiveSessions {
			args = map[string]any{}
		}
		_, res := callLive(t, ct, name, args)
		require.NotNil(t, res)
		require.True(t, res.IsError, name)
		require.NotEmpty(t, res.Content)
		text, ok := res.Content[0].(*mcp.TextContent)
		require.True(t, ok)
		assert.Contains(t, text.Text, reason, name)
	}
}

// Measured: the full catalog with the live tools, 102,473 bytes. Increases
// need review, as fullCatalogBudget's do.
const fullLiveCatalogBudget = 103_000

func TestNewServer_CatalogWithLiveToolsFitsBudget(t *testing.T) {
	tools := listCatalog(t, newServer(t.Context(), ServeOptions{
		Service: service.NewDirectBackend(dbtest.OpenTestDB(t), nil, withTestDocbank()),
	}))
	live := listCatalog(t, newServer(t.Context(), ServeOptions{
		Service: &fakeLive{SessionService: service.NewDirectBackend(dbtest.OpenTestDB(t), nil)},
	}))
	added := 0
	for _, tool := range live.Tools {
		if slices.Contains(liveToolNames, tool.Name) {
			tools.Tools = append(tools.Tools, tool)
			added++
		}
	}
	require.Equal(t, len(liveToolNames), added)
	require.NoError(t, checkCatalogBudget(tools, fullLiveCatalogBudget))
}

type liveTestCtxKey struct{}

// TestNewServerAsksForLiveWithTheCallersContext: whether the live tools
// are offered is found out (a daemon lookup) within the caller's context.
func TestNewServerAsksForLiveWithTheCallersContext(t *testing.T) {
	live := &fakeLive{SessionService: service.NewDirectBackend(dbtest.OpenTestDB(t), nil)}
	ctx := context.WithValue(t.Context(), liveTestCtxKey{}, "the caller's")
	newServer(ctx, ServeOptions{Service: live})
	require.NotNil(t, live.supportsCtx)
	assert.Equal(t, "the caller's", live.supportsCtx.Value(liveTestCtxKey{}))
}
