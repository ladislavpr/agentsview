package pty

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/live"
)

const sessionB = "bbbbbbbb-0000-4000-8000-000000000002"

func builtinSession(id, terminalID string, status live.Status) live.Session {
	return live.Session{
		ID:       id,
		Status:   status,
		Terminal: live.Terminal{App: live.TerminalAppBuiltin, ID: terminalID},
	}
}

func TestPlanQuit(t *testing.T) {
	const sessionC = "cccccccc-0000-4000-8000-000000000003"
	snap := live.Snapshot{Sessions: []live.Session{
		builtinSession(sessionA, "t1", live.StatusWorking),
		builtinSession(sessionB, "t2", live.StatusWaiting),
		builtinSession(sessionC, "t3", live.StatusIdle),
		builtinSession("dddddddd-0000-4000-8000-000000000004", "t4", live.StatusWorking), // its terminal ended
		builtinSession("pid-42", "t5", live.StatusIdle),                                  // no session ID yet
		{ID: "eeeeeeee-0000-4000-8000-000000000005", Status: live.StatusWorking, Terminal: live.Terminal{App: "iterm"}},
	}}
	running := map[string]bool{"t1": true, "t2": true, "t3": true, "t5": true}
	plan := PlanQuit(snap, func(id string) bool { return running[id] })

	ids := func(sessions []live.Session) []string {
		var out []string
		for _, s := range sessions {
			out = append(out, s.ID)
		}
		return out
	}
	assert.Equal(t, []string{sessionA, sessionB, sessionC}, ids(plan.Sessions))
	assert.Equal(t, []string{sessionA, sessionB}, ids(plan.MidTurn))
}

func TestRecordsAreOwnerOnlyAndTakenOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", RecordsFileName)
	sessions := []live.Session{{ID: sessionA}, {ID: sessionB}}
	require.NoError(t, SaveRecords(path, sessions))
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}

	ids, err := TakeRecords(path)
	require.NoError(t, err)
	assert.Equal(t, []string{sessionA, sessionB}, ids)
	ids, err = TakeRecords(path)
	require.NoError(t, err)
	assert.Empty(t, ids, "a failing resume is not repeated at every start")

	require.NoError(t, SaveRecords(path, sessions))
	require.NoError(t, SaveRecords(path, nil))
	_, err = os.Stat(path)
	assert.True(t, os.IsNotExist(err), "no sessions, no record")
}

func TestTakeRecordsDropsJunk(t *testing.T) {
	path := filepath.Join(t.TempDir(), RecordsFileName)
	tests := []struct {
		name    string
		data    string
		want    []string
		wantErr bool
	}{
		{
			name: "entries that are not session IDs",
			data: `[{"session_id":1},null,{"session_id":"pid-4"},{"session_id":"` + sessionB + `"},{"session_id":"` + sessionB + `"}]`,
			want: []string{sessionB},
		},
		{name: "not JSON", data: `{nope`, wantErr: true},
		{name: "not a list", data: `{"session_id":"` + sessionA + `"}`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(path, []byte(tt.data), 0o600))
			ids, err := TakeRecords(path)
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.want, ids)
			_, err = os.Stat(path)
			assert.True(t, os.IsNotExist(err))
		})
	}
}
