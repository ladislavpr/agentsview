package pty

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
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
	// Claude Code names my.repo, my_repo and my-repo's folder alike.
	twin := filepath.Join(root, "my-repo")
	long := mkdir(t, filepath.Join(root, strings.Repeat("a", 90), strings.Repeat("b", 90), strings.Repeat("c", 90)))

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
			name: "the newest folder of the project's name that still exists",
			setup: func(t *testing.T, projects string) {
				t.Helper()
				writeTranscript(t, projects, repo, sessionA, repo, twin)
			},
			want: repo,
		},
		{
			name: "a long folder name Claude Code shortened",
			setup: func(t *testing.T, projects string) {
				t.Helper()
				name := live.ProjectDirName(long)
				require.Greater(t, len(name), 200)
				dir := mkdir(t, filepath.Join(projects, name[:200]+"-1k2j3h"))
				require.NoError(t, os.WriteFile(filepath.Join(dir, sessionA+".jsonl"),
					[]byte(transcriptLine(t, long)+"\n"+transcriptLine(t, worktree)+"\n"), 0o600))
			},
			want: long,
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
	// ended are the terminals whose command has exited.
	ended map[string]bool
}

func (f *fakeOpener) Open(_ context.Context, req OpenRequest) (Info, error) {
	if f.err != nil {
		return Info{}, f.err
	}
	f.requests = append(f.requests, req)
	return Info{ID: fmt.Sprintf("t%d", len(f.requests)), Cwd: req.Cwd}, nil
}

func (f *fakeOpener) IsRunning(id string) bool { return !f.ended[id] }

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
	opener := &fakeOpener{ended: map[string]bool{}}
	sessions := &fakeSessions{}
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	l := &Launcher{
		terminals: opener,
		claudeDir: claudeDir,
		sessions:  sessions,
		now:       func() time.Time { return now },
		recent:    map[string]reservation{},
	}
	return l, opener, sessions, &now, repo
}

func TestResumeOpensClaudeInTheTranscriptsFolder(t *testing.T) {
	l, opener, _, _, repo := newTestLauncher(t)
	launch, err := l.Resume(t.Context(), sessionA, ResumeOptions{})
	require.NoError(t, err)
	assert.Equal(t, "t1", launch.ID)
	assert.Equal(t, "claude --resume "+sessionA, launch.Command)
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

func TestLauncherRunsTheConfiguredClaude(t *testing.T) {
	tests := []struct {
		binary string
		want   string
	}{
		{"", "claude"},
		{"  /opt/bin/claude ", "/opt/bin/claude"},
		{"/Users/me/Claude Tools/claude", `'/Users/me/Claude Tools/claude'`},
		{"/opt/it's/claude", `'/opt/it'\''s/claude'`},
		{"-x", `'-x'`},
	}
	for _, tt := range tests {
		t.Run(tt.binary, func(t *testing.T) {
			l, opener, _, _, repo := newTestLauncher(t)
			l.binary = tt.binary
			resumed, err := l.Resume(t.Context(), sessionA, ResumeOptions{SkipPermissions: true})
			require.NoError(t, err)
			started, err := l.Start(t.Context(), repo)
			require.NoError(t, err)
			assert.Equal(t, []OpenRequest{
				{Command: tt.want + " --resume " + sessionA + " --dangerously-skip-permissions", Cwd: repo, Title: "repo"},
				{Command: tt.want, Cwd: repo, Title: "repo"},
			}, opener.requests)
			assert.Equal(t, opener.requests[0].Command, resumed.Command, "the launch names what ran")
			assert.Equal(t, opener.requests[1].Command, started.Command)
		})
	}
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

func TestResumeAgainOnceItsTerminalEnded(t *testing.T) {
	l, opener, _, _, _ := newTestLauncher(t)
	first, err := l.Resume(t.Context(), sessionA, ResumeOptions{})
	require.NoError(t, err)

	l.Ended("another-terminal")
	_, err = l.Resume(t.Context(), sessionA, ResumeOptions{})
	require.ErrorIs(t, err, ErrRunning, "another terminal's end frees nothing")

	l.Ended(first.ID)
	second, err := l.Resume(t.Context(), sessionA, ResumeOptions{})
	require.NoError(t, err, "the terminal closed within the grace: nothing runs the session")

	// A terminal that ended before Resume returned frees its session too.
	opener.ended["t3"] = true
	l.Ended(second.ID)
	_, err = l.Resume(t.Context(), sessionA, ResumeOptions{})
	require.NoError(t, err)
	_, err = l.Resume(t.Context(), sessionA, ResumeOptions{})
	require.NoError(t, err)
	assert.Len(t, opener.requests, 4)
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

func TestResumeKeepsTheSessionForTheNextStart(t *testing.T) {
	l, _, _, _, _ := newTestLauncher(t)
	path := filepath.Join(t.TempDir(), RecordsFileName)
	records, err := LoadRecords(path)
	require.NoError(t, err)
	l.records = records

	_, err = l.Resume(t.Context(), sessionA, ResumeOptions{SkipPermissions: true})
	require.NoError(t, err)
	assert.JSONEq(t, `[{"session_id":"`+sessionA+`","skip_permissions":true}]`, readFile(t, path),
		"kept before any shutdown, so a crash loses nothing")

	_, err = l.Resume(t.Context(), sessionA, ResumeOptions{ForkSession: true})
	require.NoError(t, err)
	assert.JSONEq(t, `[{"session_id":"`+sessionA+`","skip_permissions":true}]`, readFile(t, path),
		"a fork's ID is not known until a scan finds it")
	records.Track("t2", sessionB)
	assert.JSONEq(t, `[{"session_id":"`+sessionA+`","skip_permissions":true},{"session_id":"`+sessionB+`"}]`, readFile(t, path))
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

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(data)
}

// TestLocateTranscriptFolderAcrossChunks: the transcript is read from the
// end back a chunk at a time; a cwd across a chunk boundary is found whole.
func TestLocateTranscriptFolderAcrossChunks(t *testing.T) {
	root := t.TempDir()
	repo := mkdir(t, filepath.Join(root, "my.repo"))
	older := mkdir(t, filepath.Join(root, "my_repo"))
	newest := transcriptLine(t, repo)
	field := strings.Index(newest, `"cwd":`)
	require.Positive(t, field)
	for _, k := range []int{0, 1, 7, 12, len(newest) - field - 1} {
		t.Run(strconv.Itoa(k), func(t *testing.T) {
			// The chunk boundary falls k bytes into the newest cwd field;
			// the filler after it holds no cwd.
			filler := transcriptChunk + field + k - len(newest) - 1
			pad := `{"pad":"` + strings.Repeat("x", filler-len(`{"pad":""}`)-1) + `"}` + "\n"
			require.Len(t, pad, filler)
			projects := filepath.Join(t.TempDir(), "projects")
			dir := mkdir(t, filepath.Join(projects, live.ProjectDirName(repo)))
			content := transcriptLine(t, older) + "\n" + newest + "\n" + pad
			require.NoError(t, os.WriteFile(filepath.Join(dir, sessionA+".jsonl"), []byte(content), 0o600))

			got, err := LocateTranscriptFolder(projects, sessionA)
			require.NoError(t, err)
			assert.Equal(t, repo, got)
		})
	}
}

// appTab records what ResumeElsewhere asked a terminal app to open.
type appTab struct {
	cwd  string
	argv []string
}

func TestResumeElsewhereOpensClaudeInTheTranscriptsFolder(t *testing.T) {
	l, opener, _, _, repo := newTestLauncher(t)
	l.binary = "/opt/bin/claude"
	var tabs []appTab
	open := func(_ context.Context, cwd string, argv []string) error {
		tabs = append(tabs, appTab{cwd, argv})
		return nil
	}

	dir, err := l.ResumeElsewhere(t.Context(), sessionA, repo, open)
	require.NoError(t, err)
	assert.Equal(t, repo, dir)
	assert.Equal(t, []appTab{{repo, []string{"/opt/bin/claude", "--resume", sessionA}}}, tabs)
	assert.Empty(t, opener.requests, "no built-in terminal opens")
}

func TestResumeElsewhereHoldsTheSessionForTheGrace(t *testing.T) {
	l, _, sessions, now, repo := newTestLauncher(t)
	opened := 0
	open := func(context.Context, string, []string) error { opened++; return nil }

	_, err := l.ResumeElsewhere(t.Context(), sessionA, repo, open)
	require.NoError(t, err)
	_, err = l.ResumeElsewhere(t.Context(), sessionA, repo, open)
	require.ErrorIs(t, err, ErrRunning, "the scan has not seen the new process yet")
	_, err = l.Resume(t.Context(), sessionA, ResumeOptions{})
	require.ErrorIs(t, err, ErrRunning, "nor in a built-in terminal")

	*now = now.Add(resumeGrace + time.Second)
	sessions.sessions = []live.Session{{ID: sessionA, Status: live.StatusWorking}}
	_, err = l.ResumeElsewhere(t.Context(), sessionA, repo, open)
	require.ErrorIs(t, err, ErrRunning, "the scan sees it run")
	assert.Equal(t, 1, opened)
}

func TestResumeElsewhereReleasesTheSessionWhenItFails(t *testing.T) {
	l, _, _, _, repo := newTestLauncher(t)
	_, err := l.ResumeElsewhere(t.Context(), sessionA, repo, func(context.Context, string, []string) error {
		return errors.New("no such app")
	})
	require.ErrorContains(t, err, "no such app")

	_, err = l.ResumeElsewhere(t.Context(), sessionA, repo, func(context.Context, string, []string) error { return nil })
	assert.NoError(t, err)
	_, err = l.ResumeElsewhere(t.Context(), "../x", repo, func(context.Context, string, []string) error { return nil })
	assert.ErrorIs(t, err, ErrInvalidSessionID)
}

func TestFolderTellsWhatAResumeWouldDo(t *testing.T) {
	l, opener, sessions, now, repo := newTestLauncher(t)
	transcript := filepath.Join(l.claudeDir, "projects", live.ProjectDirName(repo), sessionA+".jsonl")
	changed := time.Date(2026, 11, 30, 8, 15, 0, 0, time.UTC)
	require.NoError(t, os.Chtimes(transcript, changed, changed))

	dir, lastActivity, err := l.Folder(t.Context(), sessionA)
	require.NoError(t, err)
	assert.Equal(t, repo, dir)
	assert.True(t, changed.Equal(lastActivity), "the transcript's last change: %v", lastActivity)
	assert.Empty(t, opener.requests, "nothing is resumed")
	_, err = l.Resume(t.Context(), sessionA, ResumeOptions{})
	require.NoError(t, err, "nor held back")

	_, _, err = l.Folder(t.Context(), sessionA)
	require.ErrorIs(t, err, ErrRunning, "just resumed")

	*now = now.Add(resumeGrace + time.Second)
	sessions.sessions = []live.Session{{ID: sessionA, Status: live.StatusIdle}}
	_, _, err = l.Folder(t.Context(), sessionA)
	require.ErrorIs(t, err, ErrRunning, "running")

	_, _, err = l.Folder(t.Context(), "bbbbbbbb-0000-4000-8000-000000000002")
	require.ErrorIs(t, err, ErrNoTranscript)
	_, _, err = l.Folder(t.Context(), "BBBBBBBB-0000-4000-8000-000000000002")
	require.ErrorIs(t, err, ErrInvalidSessionID)
}

// TestResumeRefusesAnotherFolderThanExpected: the user allowed a resume in
// one folder; a transcript that names another one since is refused, in a
// built-in terminal and elsewhere.
func TestResumeRefusesAnotherFolderThanExpected(t *testing.T) {
	l, opener, _, _, repo := newTestLauncher(t)
	approved := repo
	moved := mkdir(t, filepath.Join(t.TempDir(), "repo"))
	// The session entered a worktree: Claude Code moved its transcript to
	// the worktree's project folder, and the newest transcript counts.
	path := writeTranscript(t, filepath.Join(l.claudeDir, "projects"), moved, sessionA, moved)
	later := time.Now().Add(time.Hour)
	require.NoError(t, os.Chtimes(path, later, later))

	_, err := l.Resume(t.Context(), sessionA, ResumeOptions{Folder: approved})
	require.ErrorIs(t, err, ErrFolderChanged)
	opened := 0
	_, err = l.ResumeElsewhere(t.Context(), sessionA, approved, func(context.Context, string, []string) error { opened++; return nil })
	require.ErrorIs(t, err, ErrFolderChanged)
	assert.Empty(t, opener.requests)
	assert.Zero(t, opened)

	launch, err := l.Resume(t.Context(), sessionA, ResumeOptions{Folder: moved})
	require.NoError(t, err, "the refusals held nothing back")
	assert.Equal(t, moved, launch.Cwd)
}

func TestHoldRefusesASessionThatRunsOrIsHeld(t *testing.T) {
	l, _, sessions, _, _ := newTestLauncher(t)

	release, err := l.Hold(t.Context(), sessionA)
	require.NoError(t, err)
	_, err = l.Hold(t.Context(), sessionA)
	require.ErrorIs(t, err, ErrRunning, "the scan has not seen the new process yet")
	_, err = l.Resume(t.Context(), sessionA, ResumeOptions{})
	require.ErrorIs(t, err, ErrRunning, "nor in a built-in terminal")

	// A resume that did not start lets the next one go ahead.
	release()
	release, err = l.Hold(t.Context(), sessionA)
	require.NoError(t, err)
	release()

	sessions.sessions = []live.Session{{ID: sessionA, Status: live.StatusWorking}}
	_, err = l.Hold(t.Context(), sessionA)
	require.ErrorIs(t, err, ErrRunning, "the scan sees it run")
	// The refusal held nothing: once it ends, it resumes at once.
	sessions.sessions = nil
	_, err = l.Hold(t.Context(), sessionA)
	require.NoError(t, err)
	_, err = l.Hold(t.Context(), "../x")
	require.ErrorIs(t, err, ErrInvalidSessionID)
}
