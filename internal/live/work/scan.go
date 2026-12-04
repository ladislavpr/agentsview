package work

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// transcriptWork is what a session worked on, read from its transcript. A
// session's process stays in the directory it was started in, but the
// session may change code in other repos (`cd` elsewhere, edit files by
// absolute path) and open pull requests there.
type transcriptWork struct {
	// dirs are the directories the session changed files in, or committed,
	// pushed or opened a pull request from, most recent first. branch is
	// the branch its latest commit or push there reported; empty when the
	// latest work there was an edit (or git printed nothing).
	dirs []workDir
	// createdPRs are the pull requests the session opened with
	// `gh pr create`, most recent first.
	createdPRs []string
	// editedFiles are the files the session changed with its edit tools
	// (absolute paths as the model wrote them), most recent first, each with
	// when its last successful edit finished.
	editedFiles []editedFile
}

type workDir struct {
	dir    string
	branch string
}

type editedFile struct {
	path string
	at   time.Time
}

const (
	pathArg = `("[^"]+"|'[^']+'|[^\s;&|)]+)`
	// maxPending bounds the tool calls whose output is still to come; more
	// than this many means outputs were lost, and the waiting list starts
	// over.
	maxPending = 50
)

var (
	prURLPattern = regexp.MustCompile(`https://github\.com/[\w.-]+/[\w.-]+/pull/\d+`)
	// cdPattern is a `cd` at the start of the command, a line, or after
	// `;`, `&&`, `||`, `|` or `(`.
	cdPattern = regexp.MustCompile(`(?:^|[;&|(\n]\s*)cd\s+` + pathArg)
	// gitWorkPattern is a commit or push, with the `-C` directory belonging
	// to that git call.
	gitWorkPattern  = regexp.MustCompile(`\bgit\s+(?:-C\s+` + pathArg + `\s+)?(?:commit|push)\b`)
	prCreatePattern = regexp.MustCompile(`\bgh\s+pr\s+create\b`)
	// `git commit` prints "[branch sha] subject"; `git push` prints
	// "old..new  branch -> branch".
	commitBranchPattern = regexp.MustCompile(`(?m)^\[([^\s\]]+)(?: \(root-commit\))? [0-9a-f]{7,40}\]`)
	pushBranchPattern   = regexp.MustCompile(`(?m)^\s*[*+-]?\s*(?:\[new branch\]|[0-9a-f]{7,40}\.\.\.?[0-9a-f]{7,40})\s+(\S+) -> \S+`)
)

var editTools = map[string]bool{"Edit": true, "Write": true, "MultiEdit": true, "NotebookEdit": true}

// scanState folds transcript lines into what the session worked on.
type scanState struct {
	home string
	// dirs maps a directory to when it was last worked in and the branch
	// git reported then; dirOrder keeps first-insertion order, which breaks
	// ties between equal times.
	dirs     map[string]*dirEntry
	dirOrder []string
	// prs maps a created PR URL to when it was created.
	prs      map[string]time.Time
	prOrder  []string
	files    map[string]time.Time
	fileOrd  []string
	pending  map[string]pendingCall
	lastCwd  string
	lastAt   time.Time
}

type dirEntry struct {
	at     time.Time
	branch string
}

// pendingCall is a tool call whose output tells a branch, a created PR, or
// whether an edit happened.
type pendingCall struct {
	dir      string
	prCreate bool
	// file is the file an edit tool call changes, once its output says it
	// succeeded.
	file string
}

func newScanState(home string) *scanState {
	return &scanState{
		home:    home,
		dirs:    map[string]*dirEntry{},
		prs:     map[string]time.Time{},
		files:   map[string]time.Time{},
		pending: map[string]pendingCall{},
	}
}

func (s *scanState) setDir(dir string, e dirEntry) {
	if _, ok := s.dirs[dir]; !ok {
		s.dirOrder = append(s.dirOrder, dir)
	}
	s.dirs[dir] = &e
}

func (s *scanState) toAbsolute(path, base string) string {
	unquoted := path
	if len(path) >= 2 && (path[0] == '"' || path[0] == '\'') && path[len(path)-1] == path[0] {
		unquoted = path[1 : len(path)-1]
	}
	if unquoted == "~" || strings.HasPrefix(unquoted, "~/") {
		return s.home + unquoted[1:]
	}
	if filepath.IsAbs(unquoted) {
		return unquoted
	}
	return filepath.Join(base, unquoted)
}

// dirAt returns the directory the command part at index runs in: the last
// `cd` before it, else base.
func (s *scanState) dirAt(command string, index int, base string) string {
	dir := base
	for _, m := range cdPattern.FindAllStringSubmatchIndex(command, -1) {
		if m[0] >= index {
			break
		}
		dir = s.toAbsolute(command[m[2]:m[3]], dir)
	}
	return dir
}

type toolBlock struct {
	Type      string         `json:"type"`
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Input     jsontext.Value `json:"input"`
	ToolUseID string         `json:"tool_use_id"`
	Content   jsontext.Value `json:"content"`
	IsError   jsontext.Value `json:"is_error"`
}

type toolInput struct {
	FilePath     jsontext.Value `json:"file_path"`
	NotebookPath jsontext.Value `json:"notebook_path"`
	Command      jsontext.Value `json:"command"`
}

type scanLine struct {
	Type      string         `json:"type"`
	Cwd       jsontext.Value `json:"cwd"`
	Timestamp jsontext.Value `json:"timestamp"`
	Message   *struct {
		Content jsontext.Value `json:"content"`
	} `json:"message"`
}

// lenient decodes transcript JSON the way JSON.parse accepts it.
var lenient = json.JoinOptions(jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true))

// str returns a JSON string value, or false for any other kind.
func str(v jsontext.Value) (string, bool) {
	if v.Kind() != '"' {
		return "", false
	}
	var s string
	if err := json.Unmarshal(v, &s, lenient); err != nil {
		return "", false
	}
	return s, true
}

func (s *scanState) scanToolUse(b toolBlock, base string, at time.Time) {
	var input toolInput
	if b.Input.Kind() == '{' {
		_ = json.Unmarshal(b.Input, &input, lenient)
	}
	if editTools[b.Name] {
		file, ok := str(input.FilePath)
		if !ok {
			file, ok = str(input.NotebookPath)
		}
		if ok && filepath.IsAbs(file) {
			s.setDir(filepath.Dir(file), dirEntry{at: at})
			// The file counts as edited only once the call succeeds (a
			// rejected or failed edit changes nothing): see scanToolResult.
			if b.ID != "" {
				s.awaitOutput(b.ID, pendingCall{dir: filepath.Dir(file), file: file})
			}
		}
		return
	}
	command, ok := str(input.Command)
	if b.Name != "Bash" || !ok {
		return
	}
	var last *pendingCall
	for _, m := range gitWorkPattern.FindAllStringSubmatchIndex(command, -1) {
		runDir := s.dirAt(command, m[0], base)
		dir := runDir
		if m[2] >= 0 {
			dir = s.toAbsolute(command[m[2]:m[3]], runDir)
		}
		last = &pendingCall{dir: dir}
		s.setDir(dir, dirEntry{at: at})
	}
	for _, m := range prCreatePattern.FindAllStringIndex(command, -1) {
		dir := s.dirAt(command, m[0], base)
		last = &pendingCall{dir: dir, prCreate: true}
		branch := ""
		if e, ok := s.dirs[dir]; ok {
			branch = e.branch
		}
		s.setDir(dir, dirEntry{at: at, branch: branch})
	}
	if last != nil && b.ID != "" {
		s.awaitOutput(b.ID, *last)
	}
}

func (s *scanState) awaitOutput(id string, call pendingCall) {
	if len(s.pending) >= maxPending {
		clear(s.pending)
	}
	s.pending[id] = call
}

// textOf returns a tool result's text: the string, or the text parts of an
// array joined by newlines.
func textOf(content jsontext.Value) string {
	if text, ok := str(content); ok {
		return text
	}
	if content.Kind() != '[' {
		return ""
	}
	var parts []jsontext.Value
	if err := json.Unmarshal(content, &parts, lenient); err != nil {
		return ""
	}
	texts := make([]string, 0, len(parts))
	for _, p := range parts {
		var part struct {
			Text jsontext.Value `json:"text"`
		}
		text := ""
		if p.Kind() == '{' && json.Unmarshal(p, &part, lenient) == nil {
			text, _ = str(part.Text)
		}
		texts = append(texts, text)
	}
	return strings.Join(texts, "\n")
}

func (s *scanState) scanToolResult(b toolBlock, at time.Time) {
	call, ok := s.pending[b.ToolUseID]
	if b.ToolUseID == "" || !ok {
		return
	}
	delete(s.pending, b.ToolUseID)
	if call.file != "" {
		if string(b.IsError) != "true" {
			if _, seen := s.files[call.file]; !seen {
				s.fileOrd = append(s.fileOrd, call.file)
			}
			s.files[call.file] = at
		}
		return
	}
	output := textOf(b.Content)
	if call.prCreate {
		for _, url := range prURLPattern.FindAllString(output, -1) {
			if _, seen := s.prs[url]; !seen {
				s.prOrder = append(s.prOrder, url)
			}
			s.prs[url] = at
		}
	}
	branch := ""
	if m := commitBranchPattern.FindStringSubmatch(output); m != nil {
		branch = m[1]
	} else if m := pushBranchPattern.FindStringSubmatch(output); m != nil {
		branch = m[1]
	}
	if e, ok := s.dirs[call.dir]; ok && branch != "" {
		e.branch = branch
	}
}

var (
	apiRequestPrefix = []byte(`{"type":"api-request`)
	toolUseMarker    = []byte(`"type":"tool_use"`)
	toolResultMarker = []byte(`"type":"tool_result"`)
)

// scan folds one transcript line into the state. cwd is the session's
// directory, used until a line records the Bash tool's.
func (s *scanState) scan(raw []byte, cwd string) {
	// Replayed API requests repeat earlier tool calls (and carry no cwd).
	if bytes.HasPrefix(raw, apiRequestPrefix) {
		return
	}
	// Parse only tool calls, and the outputs of the calls waited for; skip
	// the rest (most of the bytes) without parsing.
	isCall := bytes.Contains(raw, toolUseMarker)
	if !isCall && !s.awaitedOutput(raw) {
		return
	}
	var l scanLine
	if err := json.Unmarshal(raw, &l, lenient); err != nil {
		return
	}
	if l.Type != "assistant" && l.Type != "user" {
		return
	}
	if l.Message == nil || l.Message.Content.Kind() != '[' {
		return
	}
	var blocks []jsontext.Value
	if err := json.Unmarshal(l.Message.Content, &blocks, lenient); err != nil {
		return
	}

	// The line's cwd is the Bash tool's working directory, which Claude
	// Code keeps between calls and resets when a `cd` leaves the allowed
	// directories. A `cd` inside a command still counts.
	if c, ok := str(l.Cwd); ok {
		s.lastCwd = c
	}
	base := cwd
	if s.lastCwd != "" {
		base = s.lastCwd
	}
	at := s.lastAt
	if ts, ok := str(l.Timestamp); ok {
		if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
			at = t
		}
	}
	s.lastAt = at

	for _, raw := range blocks {
		var b toolBlock
		if raw.Kind() != '{' || json.Unmarshal(raw, &b, lenient) != nil {
			continue
		}
		switch b.Type {
		case "tool_use":
			s.scanToolUse(b, base, at)
		case "tool_result":
			s.scanToolResult(b, at)
		}
	}
}

func (s *scanState) awaitedOutput(raw []byte) bool {
	if len(s.pending) == 0 || !bytes.Contains(raw, toolResultMarker) {
		return false
	}
	for id := range s.pending {
		if bytes.Contains(raw, []byte(id)) {
			return true
		}
	}
	return false
}

// timed is a value with the time it was last seen and its first-seen rank.
type timed[T any] struct {
	value T
	at    time.Time
	rank  int
}

// newestFirst sorts by time, newest first; ties keep their rank order.
func newestFirst[T any](items []timed[T]) []T {
	slices.SortStableFunc(items, func(a, b timed[T]) int {
		if c := b.at.Compare(a.at); c != 0 {
			return c
		}
		return a.rank - b.rank
	})
	out := make([]T, len(items))
	for i, it := range items {
		out[i] = it.value
	}
	return out
}

// mergeWork merges the states of a transcript and its subagents'.
func mergeWork(states []*scanState) transcriptWork {
	type dirAt struct {
		entry dirEntry
		rank  int
	}
	dirs := map[string]*dirAt{}
	prs := map[string]*timed[string]{}
	files := map[string]*timed[editedFile]{}
	rank := 0
	for _, s := range states {
		for _, dir := range s.dirOrder {
			e := *s.dirs[dir]
			if old, ok := dirs[dir]; !ok {
				dirs[dir] = &dirAt{entry: e, rank: rank}
				rank++
			} else if !e.at.Before(old.entry.at) {
				old.entry = e
			}
		}
		for _, url := range s.prOrder {
			at := s.prs[url]
			if old, ok := prs[url]; !ok {
				prs[url] = &timed[string]{value: url, at: at, rank: rank}
				rank++
			} else if at.After(old.at) {
				old.at = at
			}
		}
		for _, path := range s.fileOrd {
			at := s.files[path]
			if old, ok := files[path]; !ok {
				files[path] = &timed[editedFile]{value: editedFile{path: path, at: at}, at: at, rank: rank}
				rank++
			} else if at.After(old.at) {
				old.at, old.value.at = at, at
			}
		}
	}
	dirItems := make([]timed[workDir], 0, len(dirs))
	for dir, d := range dirs {
		dirItems = append(dirItems, timed[workDir]{value: workDir{dir: dir, branch: d.entry.branch}, at: d.entry.at, rank: d.rank})
	}
	prItems := make([]timed[string], 0, len(prs))
	for _, p := range prs {
		prItems = append(prItems, *p)
	}
	fileItems := make([]timed[editedFile], 0, len(files))
	for _, f := range files {
		fileItems = append(fileItems, *f)
	}
	return transcriptWork{
		dirs:        newestFirst(dirItems),
		createdPRs:  newestFirst(prItems),
		editedFiles: newestFirst(fileItems),
	}
}

// snapshot copies what mergeWork reads, so a later scan of the same file
// does not change it.
func (s *scanState) snapshot() *scanState {
	c := &scanState{
		dirs:     make(map[string]*dirEntry, len(s.dirs)),
		dirOrder: slices.Clone(s.dirOrder),
		prs:      maps.Clone(s.prs),
		prOrder:  slices.Clone(s.prOrder),
		files:    maps.Clone(s.files),
		fileOrd:  slices.Clone(s.fileOrd),
	}
	for dir, e := range s.dirs {
		copied := *e
		c.dirs[dir] = &copied
	}
	return c
}

// scanTranscript scans a whole transcript at once, by the same rules as
// the incremental reader.
func scanTranscript(lines []string, cwd, home string) transcriptWork {
	s := newScanState(home)
	for _, l := range lines {
		s.scan([]byte(l), cwd)
	}
	return mergeWork([]*scanState{s})
}
