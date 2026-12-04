//go:build !windows

package work

import (
	"encoding/json/v2"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testCwd = "/work/started-here"

// tline is a transcript line; cwd is the Bash tool's directory Claude Code
// records on each line.
func tline(t *testing.T, typ string, block map[string]any, extra map[string]any) string {
	t.Helper()
	l := map[string]any{"type": typ, "message": map[string]any{"content": []any{block}}}
	maps.Copy(l, extra)
	out, err := json.Marshal(l)
	require.NoError(t, err)
	return string(out)
}

func toolUse(t *testing.T, id, name string, input map[string]any, extra map[string]any) string {
	t.Helper()
	return tline(t, "assistant", map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}, extra)
}

func toolResult(t *testing.T, id string, content any, extra map[string]any) string {
	t.Helper()
	return tline(t, "user", map[string]any{"type": "tool_result", "tool_use_id": id, "content": content}, extra)
}

func bash(t *testing.T, id, command string, extra map[string]any) string {
	t.Helper()
	return toolUse(t, id, "Bash", map[string]any{"command": command}, extra)
}

func at(second int) map[string]any {
	return map[string]any{"timestamp": fmt.Sprintf("2026-11-29T10:00:%02d.000Z", second)}
}

func atTime(second int) time.Time {
	return time.Date(2026, 11, 29, 10, 0, second, 0, time.UTC)
}

func with(extra map[string]any, more map[string]any) map[string]any {
	out := map[string]any{}
	maps.Copy(out, extra)
	maps.Copy(out, more)
	return out
}

func cwdAt(cwd string, second int) map[string]any {
	return with(map[string]any{"cwd": cwd}, at(second))
}

func scanLines(lines ...string) transcriptWork {
	return scanTranscript(lines, testCwd, testHome)
}

func dirNames(w transcriptWork) []string {
	out := []string{}
	for _, d := range w.dirs {
		out = append(out, d.dir)
	}
	return out
}

func TestScanRecordsEditedDirectoriesNewestFirst(t *testing.T) {
	w := scanLines(
		toolUse(t, "1", "Edit", map[string]any{"file_path": "/repos/a/src/x.ts"}, at(1)),
		toolUse(t, "2", "Write", map[string]any{"file_path": "/repos/b/README.md"}, at(2)),
		toolUse(t, "3", "Edit", map[string]any{"file_path": "/repos/a/src/y.ts"}, at(3)),
	)
	assert.Equal(t, []string{"/repos/a/src", "/repos/b"}, dirNames(w))
}

func TestScanRecordsEditedFilesWithTheirLastSuccessfulEdit(t *testing.T) {
	w := scanLines(
		toolUse(t, "1", "Edit", map[string]any{"file_path": "/repos/a/src/x.ts"}, at(1)),
		toolResult(t, "1", "ok", at(2)),
		toolUse(t, "2", "NotebookEdit", map[string]any{"notebook_path": "/repos/b/n.ipynb"}, at(3)),
		toolResult(t, "2", "ok", at(4)),
		toolUse(t, "3", "Edit", map[string]any{"file_path": "/repos/a/src/x.ts"}, at(5)),
		toolResult(t, "3", "ok", at(6)),
		toolUse(t, "4", "Read", map[string]any{"file_path": "/repos/a/read.ts"}, at(7)),
		toolResult(t, "4", "ok", at(8)),
	)
	assert.Equal(t, []editedFile{
		{path: "/repos/a/src/x.ts", at: atTime(6)},
		{path: "/repos/b/n.ipynb", at: atTime(4)},
	}, w.editedFiles)
}

func TestScanSkipsRejectedFailedAndUnansweredEdits(t *testing.T) {
	rejected := tline(t, "user", map[string]any{
		"type": "tool_result", "tool_use_id": "1",
		"content": "The user doesn't want to proceed", "is_error": true,
	}, at(2))
	w := scanLines(
		toolUse(t, "1", "Edit", map[string]any{"file_path": "/repos/a/x.ts"}, at(1)),
		rejected,
		toolUse(t, "2", "Write", map[string]any{"file_path": "/repos/a/y.ts"}, at(3)),
	)
	assert.Empty(t, w.editedFiles)
}

func TestScanIgnoresReadsAndPlainCommands(t *testing.T) {
	w := scanLines(
		toolUse(t, "1", "Read", map[string]any{"file_path": "/repos/a/x.ts"}, nil),
		bash(t, "2", "cd /repos/b && git status && git log", nil),
	)
	assert.Empty(t, w.dirs)
}

func TestScanPlacesCommitsAndPushesWhereTheyRan(t *testing.T) {
	tests := []struct {
		name    string
		command string
		extra   map[string]any
		want    string
	}{
		{"the line's cwd", "git commit -m x", map[string]any{"cwd": "/repos/a"}, "/repos/a"},
		{"a cd before it", "cd /repos/b && git commit -m x", map[string]any{"cwd": "/repos/a"}, "/repos/b"},
		{"a quoted cd on its own line", "cd \"/repos/with space\"\ngit push", nil, "/repos/with space"},
		{"a cd into the home folder", "cd ~/code/c && git push", nil, testHome + "/code/c"},
		{"a relative cd", "cd sub && git commit -m z", map[string]any{"cwd": "/repos/a"}, "/repos/a/sub"},
		{"its own git -C", `git -C "/repos/d e" push`, nil, "/repos/d e"},
		{"not another git call's -C", "git commit -m x && git -C /repos/other log", map[string]any{"cwd": "/repos/a"}, "/repos/a"},
		{"the session's directory without a recorded cwd", "git commit -m x", nil, testCwd},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, []string{tt.want}, dirNames(scanLines(bash(t, "1", tt.command, tt.extra))))
		})
	}
}

func TestScanFollowsTheRecordedCwdNotAnEarlierResetCd(t *testing.T) {
	w := scanLines(
		bash(t, "1", "cd /outside/allowed && ls", cwdAt("/repos/a", 1)),
		bash(t, "2", "git push", cwdAt("/repos/a", 2)),
	)
	assert.Equal(t, []string{"/repos/a"}, dirNames(w))
}

func TestScanSkipsReplayedAPIRequests(t *testing.T) {
	blob := `{"type":"api-request-blob","message":{"role":"assistant","content":[{"type":"tool_use","id":"9","name":"Bash","input":{"command":"git push"}}]}}`
	assert.Empty(t, scanLines(blob).dirs)
}

func TestScanCollectsPRURLsOfTheSessionsOwnPRCreate(t *testing.T) {
	w := scanLines(
		bash(t, "1", "gh pr create --title t --body b", cwdAt("/repos/a", 1)),
		toolResult(t, "1", "https://github.com/acme/a/pull/7\n", at(2)),
		bash(t, "2", "gh pr view https://github.com/other/z/pull/99", cwdAt("/repos/a", 3)),
		toolResult(t, "2", "title: https://github.com/other/z/pull/99", at(4)),
		bash(t, "3", "gh pr create --fill", cwdAt("/repos/a", 5)),
		toolResult(t, "3", []any{map[string]any{"type": "text", "text": "https://github.com/acme/a/pull/8"}}, at(6)),
	)
	assert.Equal(t, []string{"https://github.com/acme/a/pull/8", "https://github.com/acme/a/pull/7"}, w.createdPRs)
	assert.Equal(t, []workDir{{dir: "/repos/a"}}, w.dirs)
}

func TestScanRecordsTheReportedBranchUntilALaterEdit(t *testing.T) {
	committed := []string{
		bash(t, "1", "git commit -m x", cwdAt("/repos/a", 1)),
		toolResult(t, "1", "[feature-x 1a2b3c4] x\n 1 file changed", at(2)),
	}
	assert.Equal(t, []workDir{{dir: "/repos/a", branch: "feature-x"}}, scanLines(committed...).dirs)

	pushed := scanLines(
		bash(t, "1", "git push -u origin feature-y", map[string]any{"cwd": "/repos/a"}),
		toolResult(t, "1", "To github.com:acme/a.git\n * [new branch]      feature-y -> feature-y", nil),
	)
	assert.Equal(t, []workDir{{dir: "/repos/a", branch: "feature-y"}}, pushed.dirs)

	rootCommit := scanLines(
		bash(t, "1", "git commit -m init", map[string]any{"cwd": "/repos/a"}),
		toolResult(t, "1", "[main (root-commit) 1a2b3c4] init", nil),
	)
	assert.Equal(t, []workDir{{dir: "/repos/a", branch: "main"}}, rootCommit.dirs)

	editedAfter := scanLines(append(committed,
		toolUse(t, "2", "Edit", map[string]any{"file_path": "/repos/a/x.ts"}, at(3)))...)
	assert.Equal(t, []workDir{{dir: "/repos/a"}}, editedAfter.dirs)
}

func TestScanSkipsLinesWithoutToolCallsAndNonJSON(t *testing.T) {
	w := scanLines(`{"type":"assistant","message":{"content":"hi"}}`, `not json "type":"tool_use"`)
	assert.Empty(t, w.dirs)
}

func TestScanForgetsOutputsItWaitedForTooLong(t *testing.T) {
	// The output of call 0 never came while 50 other calls waited: it is
	// forgotten, so its late result reports no branch.
	lines := []string{bash(t, "c0", "git commit -m x", map[string]any{"cwd": "/repos/lost"})}
	for i := 1; i <= maxPending; i++ {
		lines = append(lines, toolUse(t, fmt.Sprintf("e%d", i), "Edit",
			map[string]any{"file_path": fmt.Sprintf("/repos/f/%d.ts", i)}, nil))
	}
	lines = append(lines, toolResult(t, "c0", "[late 1a2b3c4] x", nil))
	w := scanLines(lines...)

	var lost workDir
	for _, d := range w.dirs {
		if d.dir == "/repos/lost" {
			lost = d
		}
	}
	assert.Equal(t, workDir{dir: "/repos/lost"}, lost)

	// Up to the bound, a late output still counts.
	lines = append(lines[:maxPending], toolResult(t, "c0", "[kept 1a2b3c4] x", nil))
	w = scanLines(lines...)
	assert.Contains(t, w.dirs, workDir{dir: "/repos/lost", branch: "kept"})
}

func TestTranscriptsReadOnlyWhatWasAppended(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "t.jsonl")
	tr := newTranscripts(testHome)
	read := func() []string {
		w, err := tr.read(t.Context(), file, testCwd)
		require.NoError(t, err)
		return dirNames(w)
	}

	writeFile(t, file, toolUse(t, "1", "Edit", map[string]any{"file_path": "/repos/a/x.ts"}, at(1))+"\n")
	assert.Equal(t, []string{"/repos/a"}, read())

	// "ů" is two bytes in UTF-8: split the line inside it.
	next := []byte(toolUse(t, "2", "Edit", map[string]any{"file_path": "/repos/ůb/y.ts"}, at(2)) + "\n")
	cut := strings.Index(string(next), "ů") + 1
	appendFile(t, file, next[:cut])
	assert.Equal(t, []string{"/repos/a"}, read())

	appendFile(t, file, next[cut:])
	assert.Equal(t, []string{"/repos/ůb", "/repos/a"}, read())
}

func TestTranscriptsReadALineLongerThanOneRead(t *testing.T) {
	file := filepath.Join(t.TempDir(), "t.jsonl")
	tr := newTranscripts(testHome)
	long := toolUse(t, "1", "Edit", map[string]any{"file_path": "/repos/long/x.ts", "pad": strings.Repeat("a", 3*readChunkBytes)}, at(1))
	// Split across two reads of the file as well.
	writeFile(t, file, long[:readChunkBytes+10])
	_, err := tr.read(t.Context(), file, testCwd)
	require.NoError(t, err)
	appendFile(t, file, []byte(long[readChunkBytes+10:]+"\n"+
		toolUse(t, "2", "Edit", map[string]any{"file_path": "/repos/next/y.ts"}, at(2))+"\n"))

	w, err := tr.read(t.Context(), file, testCwd)
	require.NoError(t, err)
	assert.Equal(t, []string{"/repos/next", "/repos/long"}, dirNames(w))
}

func TestTranscriptsSkipALineLongerThanTheLimit(t *testing.T) {
	file := filepath.Join(t.TempDir(), "t.jsonl")
	tr := newTranscripts(testHome)
	huge := toolUse(t, "1", "Edit", map[string]any{"file_path": "/repos/huge/x.ts", "pad": strings.Repeat("a", maxLineBytes)}, at(1))
	// The limit is passed in the first read; the line ends in the second.
	writeFile(t, file, huge[:maxLineBytes+10])
	_, err := tr.read(t.Context(), file, testCwd)
	require.NoError(t, err)
	appendFile(t, file, []byte(huge[maxLineBytes+10:]+"\n"+
		toolUse(t, "2", "Edit", map[string]any{"file_path": "/repos/next/y.ts"}, at(2))+"\n"))

	w, err := tr.read(t.Context(), file, testCwd)
	require.NoError(t, err)
	assert.Equal(t, []string{"/repos/next"}, dirNames(w))
}

func TestTranscriptsStartOverWhenRewrittenShorter(t *testing.T) {
	file := filepath.Join(t.TempDir(), "t.jsonl")
	tr := newTranscripts(testHome)
	writeFile(t, file, toolUse(t, "1", "Edit", map[string]any{"file_path": "/repos/a/a-long-path/x.ts"}, nil)+"\n")
	_, err := tr.read(t.Context(), file, testCwd)
	require.NoError(t, err)

	writeFile(t, file, toolUse(t, "2", "Edit", map[string]any{"file_path": "/b/y.ts"}, nil)+"\n")
	w, err := tr.read(t.Context(), file, testCwd)
	require.NoError(t, err)
	assert.Equal(t, []string{"/b"}, dirNames(w))
}

func TestTranscriptsIncludeSubagentsOrderedByTime(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "session.jsonl")
	writeFile(t, file, toolUse(t, "1", "Edit", map[string]any{"file_path": "/repos/main/x.ts"}, at(1))+"\n")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "session", "subagents"), 0o755))
	writeFile(t, filepath.Join(dir, "session", "subagents", "agent-1.jsonl"),
		toolUse(t, "2", "Write", map[string]any{"file_path": "/repos/sub/y.ts"}, at(2))+"\n")

	w, err := newTranscripts(testHome).read(t.Context(), file, testCwd)
	require.NoError(t, err)
	assert.Equal(t, []string{"/repos/sub", "/repos/main"}, dirNames(w))
}

func TestTranscriptsMissingFileIsAnError(t *testing.T) {
	_, err := newTranscripts(testHome).read(t.Context(), filepath.Join(t.TempDir(), "gone.jsonl"), testCwd)
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestTranscriptsOverlappingReadsScanEachLineOnce(t *testing.T) {
	file := filepath.Join(t.TempDir(), "t.jsonl")
	writeFile(t, file, bash(t, "1", "git commit -m x", map[string]any{"cwd": "/repos/a"})+"\n"+
		toolResult(t, "1", "[feature 1a2b3c4] x", nil)+"\n")
	tr := newTranscripts(testHome)

	var wg sync.WaitGroup
	results := make([]transcriptWork, 8)
	for i := range results {
		wg.Go(func() {
			w, err := tr.read(t.Context(), file, testCwd)
			assert.NoError(t, err)
			results[i] = w
		})
	}
	wg.Wait()
	for _, w := range results {
		// Scanning the commit line twice would leave its output unmatched
		// the second time, and the branch empty.
		assert.Equal(t, []workDir{{dir: "/repos/a", branch: "feature"}}, w.dirs)
	}
}

func TestTranscriptsPruneForgetsTranscriptsNoLiveSessionUses(t *testing.T) {
	dir := t.TempDir()
	live := filepath.Join(dir, "live.jsonl")
	gone := filepath.Join(dir, "gone.jsonl")
	sub := filepath.Join(dir, "live", "subagents", "agent-1.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(sub), 0o755))
	for _, p := range []string{live, gone, sub} {
		writeFile(t, p, toolUse(t, "1", "Edit", map[string]any{"file_path": "/repos/a/x.ts"}, nil)+"\n")
	}
	tr := newTranscripts(testHome)
	for _, p := range []string{live, gone} {
		_, err := tr.read(t.Context(), p, testCwd)
		require.NoError(t, err)
	}

	tr.prune([]string{live})

	tr.mu.Lock()
	defer tr.mu.Unlock()
	assert.ElementsMatch(t, []string{live, sub}, keysOf(tr.files))
}

func keysOf[V any](m map[string]V) []string {
	out := []string{}
	for k := range m {
		out = append(out, k)
	}
	return out
}
