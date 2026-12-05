package lifecycle

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"time"

	"go.kenn.io/kit/atomicfile"
)

const (
	worktreesFileName = "live-worktrees.json"
	// maxWorktreesFileBytes bounds the records file; each record is a
	// path and a branch.
	maxWorktreesFileBytes = 8 << 20
	// launchQuiet is how long after a session started in a folder Cleanup
	// refuses to remove it: the new claude shows in the live scan only
	// once it registered, which takes a few seconds.
	launchQuiet = time.Minute
)

// errSaveWorktrees reports a records file that could not be written; the
// cause is left out, since its message names the file.
var errSaveWorktrees = errors.New("the record of the app's worktrees could not be saved")

// worktreeRecord is a worktree Create made.
type worktreeRecord struct {
	// Branch is the branch Create checked out in it.
	Branch string `json:"branch"`
	// BranchCreated reports that Create made the branch too; only then
	// may Cleanup delete it.
	BranchCreated bool `json:"branch_created"`
}

// WorktreeRecords remembers the worktrees Create made, by folder, in
// <data dir>/live-worktrees.json (mode 0600, replaced atomically), so that
// Cleanup removes only those and deletes only the branches Create made. It
// also gives Create and Cleanup one turn at a time per worktree folder and
// remembers when a session last started in each. It is state of the data
// dir, not of one Service: the caller makes one and passes it to every
// Service it builds.
type WorktreeRecords struct {
	// path is the records file; empty keeps the records in memory.
	path string
	now  func() time.Time

	mu       sync.Mutex
	memory   map[string]worktreeRecord
	turns    map[string]chan struct{}
	launched map[string]time.Time
}

// NewWorktreeRecords returns the records of dataDir; with an empty dataDir
// they are kept in memory only.
func NewWorktreeRecords(dataDir string) *WorktreeRecords {
	w := &WorktreeRecords{
		now:      time.Now,
		memory:   map[string]worktreeRecord{},
		turns:    map[string]chan struct{}{},
		launched: map[string]time.Time{},
	}
	if dataDir != "" {
		w.path = filepath.Join(dataDir, worktreesFileName)
	}
	return w
}

// take waits for folder's turn (a canonical path) and returns the func that
// ends it.
func (w *WorktreeRecords) take(ctx context.Context, folder string) (func(), error) {
	w.mu.Lock()
	turn := w.turns[folder]
	if turn == nil {
		turn = make(chan struct{}, 1)
		w.turns[folder] = turn
	}
	w.mu.Unlock()
	select {
	case turn <- struct{}{}:
		return func() { <-turn }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// started notes that a session started in folder now.
func (w *WorktreeRecords) started(folder string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := w.now()
	for path, at := range w.launched {
		if now.Sub(at) >= launchQuiet {
			delete(w.launched, path)
		}
	}
	w.launched[folder] = now
}

// startedRecently reports whether a session started in folder less than
// launchQuiet ago.
func (w *WorktreeRecords) startedRecently(folder string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	at, ok := w.launched[folder]
	return ok && w.now().Sub(at) < launchQuiet
}

// get returns the record of folder.
func (w *WorktreeRecords) get(folder string) (worktreeRecord, bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	records, err := w.load()
	if err != nil {
		return worktreeRecord{}, false, err
	}
	rec, ok := records[folder]
	return rec, ok, nil
}

// find returns the recorded worktree that holds path (a canonical path),
// the innermost one when worktrees nest, with its record.
func (w *WorktreeRecords) find(path string) (string, worktreeRecord, bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	records, err := w.load()
	if err != nil {
		return "", worktreeRecord{}, false, err
	}
	found := ""
	for folder := range records {
		if within(path, folder, true) && len(folder) > len(found) {
			found = folder
		}
	}
	return found, records[found], found != "", nil
}

// put records folder; a nil rec forgets it.
func (w *WorktreeRecords) put(folder string, rec *worktreeRecord) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	records, err := w.load()
	if err != nil {
		return err
	}
	next := maps.Clone(records)
	if rec == nil {
		delete(next, folder)
	} else {
		next[folder] = *rec
	}
	return w.save(next)
}

// load reads the records; a missing file holds none.
func (w *WorktreeRecords) load() (map[string]worktreeRecord, error) {
	if w.path == "" {
		return w.memory, nil
	}
	info, err := os.Stat(w.path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]worktreeRecord{}, nil
	}
	if err != nil || info.Size() > maxWorktreesFileBytes {
		return nil, ErrRecordsUnreadable
	}
	data, err := os.ReadFile(w.path)
	if err != nil {
		return nil, ErrRecordsUnreadable
	}
	records := map[string]worktreeRecord{}
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, ErrRecordsUnreadable
	}
	return records, nil
}

// save replaces the records file atomically, private to the user.
func (w *WorktreeRecords) save(records map[string]worktreeRecord) error {
	if w.path == "" {
		w.memory = records
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(w.path), 0o700); err != nil {
		return errSaveWorktrees
	}
	data, err := json.Marshal(records, json.Deterministic(true), jsontext.Multiline(true))
	if err != nil {
		return errSaveWorktrees
	}
	if err := atomicfile.WriteFile(w.path, data, atomicfile.WithPrivate()); err != nil {
		return errSaveWorktrees
	}
	return nil
}
