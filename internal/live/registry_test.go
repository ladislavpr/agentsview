//go:build !windows

package live

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegistryStatus(t *testing.T) {
	tests := []struct {
		in   any
		want Status
	}{
		{"busy", StatusWorking},
		{"idle", StatusIdle},
		{"waiting", StatusWaiting},
		// Unknown or missing values leave the status to the heuristics.
		{"compacting", ""},
		{nil, ""},
		{float64(3), ""},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, registryStatus(tt.in), "%v", tt.in)
	}
}

func TestReadRegistry(t *testing.T) {
	writeFile := func(t *testing.T, path, data string) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(data), 0o600))
	}

	t.Run("missing directory", func(t *testing.T) {
		assert.Nil(t, readRegistry(filepath.Join(t.TempDir(), "missing"), t.TempDir()))
	})

	t.Run("reads status, session and cwd by pid", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "123.json"),
			`{"pid":123,"sessionId":"abc","cwd":"/repo","status":"waiting","waitingFor":"permission prompt"}`)

		reg := readRegistry(dir, filepath.Join(dir, "projects"))
		require.NotNil(t, reg)
		assert.Equal(t, registryEntry{status: StatusWaiting, sessionID: "abc", cwd: "/repo"}, reg.entries[123])
	})

	t.Run("points at the transcript only when it exists", func(t *testing.T) {
		dir := t.TempDir()
		projects := filepath.Join(dir, "projects")
		transcript := filepath.Join(projects, "-repo", "abc.jsonl")
		writeFile(t, transcript, "")
		writeFile(t, filepath.Join(dir, "sessions", "10.json"), `{"pid":10,"sessionId":"abc","cwd":"/repo","status":"busy"}`)
		writeFile(t, filepath.Join(dir, "sessions", "11.json"), `{"pid":11,"sessionId":"none-yet","cwd":"/repo","status":"idle"}`)

		reg := readRegistry(filepath.Join(dir, "sessions"), projects)
		require.NotNil(t, reg)
		assert.Equal(t, transcript, reg.entries[10].transcriptPath)
		assert.Empty(t, reg.entries[11].transcriptPath)
	})

	t.Run("skips half-written, invalid and foreign files as entries", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "1.json"), `{"pid": 1, "sessionId": "a"`)
		writeFile(t, filepath.Join(dir, "2.json"), `{"pid":"2","sessionId":"b","cwd":"/r","status":"idle"}`)
		writeFile(t, filepath.Join(dir, "3.json"), `{"pid":3,"cwd":"/r","status":"idle"}`)
		writeFile(t, filepath.Join(dir, "4.abcdef.key"), "secret")
		writeFile(t, filepath.Join(dir, "notes.json"), `{"pid":5,"sessionId":"e","cwd":"/r","status":"idle"}`)

		reg := readRegistry(dir, dir)
		require.NotNil(t, reg)
		assert.Empty(t, reg.entries)
		// A half-written or odd file still marks its pid as a session, so the
		// session does not flicker away.
		assert.Equal(t, map[int]bool{1: true, 2: true, 3: true}, reg.pids)
	})

	t.Run("keeps an entry with an unknown status", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "7.json"), `{"pid":7,"sessionId":"g","cwd":"/r","status":"compacting"}`)

		reg := readRegistry(dir, dir)
		require.NotNil(t, reg)
		require.Contains(t, reg.entries, 7)
		assert.Empty(t, reg.entries[7].status)
	})
}

func TestSessionPIDs(t *testing.T) {
	reg := &registry{pids: map[int]bool{100: true, 200: true}}
	// 300 stands for a helper process also named claude that never registers.
	assert.Equal(t, []int{100, 200}, sessionPIDs([]int{100, 200, 300}, reg))
	// Without a registry (older Claude Code) every process is a session.
	assert.Equal(t, []int{100, 200, 300}, sessionPIDs([]int{100, 200, 300}, nil))
}

func TestProjectDir(t *testing.T) {
	tests := []struct {
		cwd, want string
	}{
		{"/home/dev/project", "-home-dev-project"},
		{"project", "project"},
		{"/", "-"},
		{"/home/j.doe/my_repo/a b", "-home-j-doe-my-repo-a-b"},
		{"/home/dev/web-zone-2", "-home-dev-web-zone-2"},
		// One dash per UTF-16 code unit, as Claude Code's JavaScript does.
		{"/aéb", "-a-b"},
		{"/a\U0001F600b", "-a--b"},
	}
	for _, tt := range tests {
		assert.Equal(t, filepath.Join("/projects", tt.want), projectDir("/projects", tt.cwd), tt.cwd)
	}
}

func TestProjectName(t *testing.T) {
	tests := []struct {
		cwd, want string
	}{
		{"/home/dev/my-repo", "my-repo"},
		{"/home/dev/my-repo/", "my-repo"},
		{"my-repo", "my-repo"},
		{"/", "/"},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, projectName(tt.cwd), tt.cwd)
	}
}
