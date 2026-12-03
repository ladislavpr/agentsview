package pty

import (
	"context"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/live"
)

const sessionA = "aaaaaaaa-0000-4000-8000-000000000001"

// transcriptLine is a transcript line recording cwd.
func transcriptLine(t *testing.T, cwd string) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{"type": "user", "cwd": cwd, "message": map[string]any{"content": "hi"}})
	require.NoError(t, err)
	return string(data)
}

// writeTranscript writes a transcript of sessionID under the project folder
// of project, recording each cwd in turn.
func writeTranscript(t *testing.T, projectsDir, project, sessionID string, cwds ...string) string {
	t.Helper()
	dir := filepath.Join(projectsDir, live.ProjectDirName(project))
	require.NoError(t, os.MkdirAll(dir, 0o700))
	lines := make([]string, 0, len(cwds))
	for _, cwd := range cwds {
		lines = append(lines, transcriptLine(t, cwd))
	}
	path := filepath.Join(dir, sessionID+".jsonl")
	require.NoError(t, os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600))
	return path
}

func mkdir(t *testing.T, path string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(path, 0o700))
	return path
}

func TestLocateTranscriptFolder(t *testing.T) {
	root := t.TempDir()
	repo := mkdir(t, filepath.Join(root, "my.repo"))
	worktree := mkdir(t, filepath.Join(root, "my.repo-wt"))
	gone := filepath.Join(root, "gone")
	weird := filepath.Join(root, "a"+string(rune(0x202e))+"b") // right-to-left override

	tests := []struct {
		name    string
		setup   func(t *testing.T, projects string)
		want    string
		wantErr error
	}{
		{
			name: "the folder the transcript recorded",
			setup: func(t *testing.T, projects string) {
				t.Helper()
				writeTranscript(t, projects, repo, sessionA, repo, filepath.Join(repo, "sub"))
			},
			want: repo,
		},
		{
			name: "a session that entered a worktree resumes there",
			setup: func(t *testing.T, projects string) {
				t.Helper()
				writeTranscript(t, projects, worktree, sessionA, repo, worktree, filepath.Join(worktree, "src"))
			},
			want: worktree,
		},
		{
			name: "the newest of two transcripts",
			setup: func(t *testing.T, projects string) {
				t.Helper()
				old := writeTranscript(t, projects, repo, sessionA, repo)
				past := time.Now().Add(-time.Hour)
				require.NoError(t, os.Chtimes(old, past, past))
				writeTranscript(t, projects, worktree, sessionA, worktree)
			},
			want: worktree,
		},
		{
			name: "no transcript",
			setup: func(t *testing.T, projects string) {
				t.Helper()
				mkdir(t, projects)
			},
			wantErr: ErrNoTranscript,
		},
		{
			name:    "no projects folder",
			setup:   func(*testing.T, string) {},
			wantErr: ErrNoTranscript,
		},
		{
			name: "no folder of its own project",
			setup: func(t *testing.T, projects string) {
				t.Helper()
				writeTranscript(t, projects, repo, sessionA, worktree)
			},
			wantErr: ErrUnknownFolder,
		},
		{
			name: "the folder is gone",
			setup: func(t *testing.T, projects string) {
				t.Helper()
				writeTranscript(t, projects, gone, sessionA, gone)
			},
			wantErr: ErrFolderGone,
		},
		{
			name: "a folder with invisible characters",
			setup: func(t *testing.T, projects string) {
				t.Helper()
				writeTranscript(t, projects, weird, sessionA, weird)
			},
			wantErr: ErrFolderNotPlain,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			projects := filepath.Join(t.TempDir(), "projects")
			tt.setup(t, projects)
			got, err := LocateTranscriptFolder(projects, sessionA)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestPlainPath(t *testing.T) {
	// An absolute path on every platform.
	abs := t.TempDir()
	for _, tt := range []struct {
		path string
		want bool
	}{
		{abs + "/My Repo", true},
		{abs + "/ünïcode/日本", true},
		{"relative/path", false},
		{abs + "/a\nb", false},
		{abs + "/a\x1bb", false},
		{abs + "/a" + string(rune(0x200b)) + "b", false}, // zero-width space
		{abs + "/a" + string(rune(0x2028)) + "b", false}, // line separator
		{abs + "/a\xffb", false},
	} {
		assert.Equal(t, tt.want, plainPath(tt.path), "%q", tt.path)
	}
}

type fakeOpener struct {
	requests []OpenRequest
	err      error
}

func (f *fakeOpener) Open(_ context.Context, req OpenRequest) (Info, error) {
	if f.err != nil {
		return Info{}, f.err
	}
	f.requests = append(f.requests, req)
	return Info{ID: "t1", Cwd: req.Cwd}, nil
}

type fakeSessions struct {
	sessions []live.Session
	err      error
}

func (f *fakeSessions) Snapshot(context.Context) (live.Snapshot, error) {
	return live.Snapshot{Sessions: f.sessions}, f.err
}

func newTestLauncher(t *testing.T) (*Launcher, *fakeOpener, *fakeSessions, *time.Time, string) {
	t.Helper()
	claudeDir := t.TempDir()
	repo := mkdir(t, filepath.Join(t.TempDir(), "repo"))
	writeTranscript(t, filepath.Join(claudeDir, "projects"), repo, sessionA, repo)
	opener := &fakeOpener{}
	sessions := &fakeSessions{}
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	l := &Launcher{
		terminals: opener,
		claudeDir: claudeDir,
		sessions:  sessions,
		now:       func() time.Time { return now },
		recent:    map[string]time.Time{},
	}
	return l, opener, sessions, &now, repo
}

func TestResumeOpensClaudeInTheTranscriptsFolder(t *testing.T) {
	l, opener, _, _, repo := newTestLauncher(t)
	info, err := l.Resume(t.Context(), sessionA, ResumeOptions{})
	require.NoError(t, err)
	assert.Equal(t, "t1", info.ID)
	assert.Equal(t, []OpenRequest{{Command: "claude --resume " + sessionA, Cwd: repo, Title: "repo"}}, opener.requests)
}

func TestResumeFlags(t *testing.T) {
	l, opener, sessions, _, _ := newTestLauncher(t)
	sessions.sessions = []live.Session{{ID: sessionA, Status: live.StatusWorking}}
	_, err := l.Resume(t.Context(), sessionA, ResumeOptions{SkipPermissions: true, ForkSession: true})
	require.NoError(t, err, "a fork starts a new session, so the original may run")
	require.Len(t, opener.requests, 1)
	assert.Equal(t, "claude --resume "+sessionA+" --dangerously-skip-permissions --fork-session", opener.requests[0].Command)
}

func TestResumeRefusesARunningOrJustResumedSession(t *testing.T) {
	l, opener, sessions, now, _ := newTestLauncher(t)

	sessions.sessions = []live.Session{{ID: sessionA, Status: live.StatusIdle}}
	_, err := l.Resume(t.Context(), sessionA, ResumeOptions{})
	require.ErrorIs(t, err, ErrRunning)

	sessions.sessions = []live.Session{{ID: sessionA, Status: live.StatusFinished}}
	_, err = l.Resume(t.Context(), sessionA, ResumeOptions{})
	require.NoError(t, err, "a refusal holds nothing, and a finished session may resume")

	sessions.sessions = nil
	_, err = l.Resume(t.Context(), sessionA, ResumeOptions{})
	require.ErrorIs(t, err, ErrRunning, "the scan has not seen the new process yet")

	*now = now.Add(resumeGrace + time.Second)
	_, err = l.Resume(t.Context(), sessionA, ResumeOptions{})
	require.NoError(t, err)
	assert.Len(t, opener.requests, 2)
}

func TestResumeReleasesTheSessionWhenItFails(t *testing.T) {
	l, opener, sessions, _, _ := newTestLauncher(t)
	opener.err = errors.New("no pty")
	_, err := l.Resume(t.Context(), sessionA, ResumeOptions{})
	require.Error(t, err)

	opener.err = nil
	sessions.err = errors.New("scan failed")
	_, err = l.Resume(t.Context(), sessionA, ResumeOptions{})
	require.ErrorContains(t, err, "scan failed")

	sessions.err = nil
	_, err = l.Resume(t.Context(), sessionA, ResumeOptions{})
	assert.NoError(t, err)
}

func TestResumeRefusesWhatIsNotASessionID(t *testing.T) {
	l, opener, _, _, _ := newTestLauncher(t)
	for _, id := range []string{"", "pid-42", strings.ToUpper(sessionA), sessionA + "; rm -rf ~", "codex:" + sessionA} {
		_, err := l.Resume(t.Context(), id, ResumeOptions{})
		require.ErrorIs(t, err, ErrInvalidSessionID, id)
	}
	assert.Empty(t, opener.requests)
}

func TestStartOpensClaudeInAFolder(t *testing.T) {
	l, opener, _, _, repo := newTestLauncher(t)
	_, err := l.Start(t.Context(), repo)
	require.NoError(t, err)
	assert.Equal(t, []OpenRequest{{Command: "claude", Cwd: repo, Title: "repo"}}, opener.requests)

	_, err = l.Start(t.Context(), "repo")
	require.ErrorIs(t, err, ErrFolderNotPlain)
	_, err = l.Start(t.Context(), repo+"\n")
	require.ErrorIs(t, err, ErrFolderNotPlain)
	assert.Len(t, opener.requests, 1)
}
