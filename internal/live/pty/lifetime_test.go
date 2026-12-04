package pty

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const sessionB = "bbbbbbbb-0000-4000-8000-000000000002"

func TestRecordsFollowTheTerminals(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", RecordsFileName)
	r, err := LoadRecords(path)
	require.NoError(t, err)

	r.Opened("t1", Record{SessionID: sessionA, SkipPermissions: true})
	assert.JSONEq(t, `[{"session_id":"`+sessionA+`","skip_permissions":true}]`, readFile(t, path),
		"written as the terminal opens, not at shutdown")
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}

	r.Opened("t2", Record{})
	r.Track("t3", "pid-42")
	assert.JSONEq(t, `[{"session_id":"`+sessionA+`","skip_permissions":true}]`, readFile(t, path),
		"no session ID yet, nothing to resume")
	r.Track("t2", sessionB)
	assert.JSONEq(t, `[{"session_id":"`+sessionA+`","skip_permissions":true},{"session_id":"`+sessionB+`"}]`, readFile(t, path))

	r.Ended("t1")
	r.Track("t1", sessionA)
	assert.JSONEq(t, `[{"session_id":"`+sessionB+`"}]`, readFile(t, path),
		"an ended terminal is dropped, and a scan from before its end adds nothing")

	r.Ended("t2")
	assert.NoFileExists(t, path, "no sessions, no record")
}

func TestRecordsCarriedOverUntilSettled(t *testing.T) {
	path := filepath.Join(t.TempDir(), RecordsFileName)
	require.NoError(t, os.WriteFile(path,
		[]byte(`[{"session_id":"`+sessionA+`","skip_permissions":true},{"session_id":"`+sessionB+`"}]`), 0o600))
	r, err := LoadRecords(path)
	require.NoError(t, err)

	taken := r.Take()
	assert.Equal(t, []Record{{SessionID: sessionA, SkipPermissions: true}, {SessionID: sessionB}}, taken)
	assert.Empty(t, r.Take(), "each is resumed once per start")

	// A new terminal keeps the sessions not settled yet: a crash while
	// they resume loses none.
	r.Opened("t1", Record{SessionID: sessionA, SkipPermissions: true})
	r.Settle(sessionA)
	assert.JSONEq(t, `[{"session_id":"`+sessionA+`","skip_permissions":true},{"session_id":"`+sessionB+`"}]`, readFile(t, path))

	next, err := LoadRecords(path)
	require.NoError(t, err)
	r.Ended("t1")
	assert.JSONEq(t, `[{"session_id":"`+sessionB+`"}]`, readFile(t, path), "the unsettled one stays for the next start")
	assert.Len(t, next.Take(), 2)
}

func TestLoadRecordsDropsJunk(t *testing.T) {
	tests := []struct {
		name    string
		data    string
		want    []Record
		wantErr bool
	}{
		{
			name: "entries that are not valid records",
			data: `[{"session_id":1},null,{"session_id":"pid-4"},{"session_id":"` + sessionA + `","skip_permissions":"yes"},` +
				`{"session_id":"` + sessionB + `","skip_permissions":true,"other":1},{"session_id":"` + sessionB + `"}]`,
			want: []Record{{SessionID: sessionB, SkipPermissions: true}},
		},
		{name: "not JSON", data: `{nope`, wantErr: true},
		{name: "not a list", data: `{"session_id":"` + sessionA + `"}`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), RecordsFileName)
			require.NoError(t, os.WriteFile(path, []byte(tt.data), 0o600))
			r, err := LoadRecords(path)
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.want, r.Take())
		})
	}
}

func TestNoRecordsKeepNothing(t *testing.T) {
	var r *Records
	r.Opened("t1", Record{SessionID: sessionA})
	r.Track("t1", sessionA)
	r.Ended("t1")
	r.Settle(sessionA)
	assert.Empty(t, r.Take())
}
