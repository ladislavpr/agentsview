package pty

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"go.kenn.io/kit/atomicfile"
)

// A pty cannot outlive the server, but a Claude Code session can be
// resumed. The server keeps a record of the sessions that run in built-in
// terminals, current at every change, so it survives a crash as well as a
// shutdown; at the next start it resumes each once, in a new built-in
// terminal.
//
// Quitting the desktop app leaves the background server running, so it
// cuts no turn off and asks nothing first.

// RecordsFileName is the record's file name in the data dir.
const RecordsFileName = "builtin-terminals.json"

// Record is a session to resume at the next start.
type Record struct {
	SessionID string `json:"session_id"`
	// SkipPermissions is the flag the user chose when the session was
	// resumed in its terminal; it is chosen again.
	SkipPermissions bool `json:"skip_permissions,omitzero"`
}

// Records keeps the record file current: a session is added once its
// terminal is known to run it, and dropped when the terminal ends. The file
// is readable by the owner only. A nil *Records keeps nothing. It is safe
// for concurrent use.
type Records struct {
	path string

	mu sync.Mutex
	// terms are the running terminals' sessions; a Record without a
	// session ID is a terminal whose session is not known yet.
	terms map[string]Record
	// ended are the terminals that ended: a scan that saw one before it
	// ended adds nothing. One short ID per terminal ever opened.
	ended map[string]bool
	// carried are the sessions the file held at the start, kept until each
	// is settled.
	carried []Record
	taken   bool
	written []byte
}

// LoadRecords returns the records kept in path. The sessions it holds stay
// in the file until Settle. A missing file is no sessions; entries that are
// not valid records are dropped, and a file that is not a list of them is
// an error, with no sessions carried over.
func LoadRecords(path string) (*Records, error) {
	r := &Records{path: path, terms: map[string]Record{}, ended: map[string]bool{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, fmt.Errorf("pty: read records: %w", err)
	}
	// Whatever the file holds is replaced at the next change.
	r.written = data
	var raw []jsontext.Value
	if err := json.Unmarshal(data, &raw); err != nil {
		return r, fmt.Errorf("pty: records: %w", err)
	}
	for _, item := range raw {
		var rec Record
		if json.Unmarshal(item, &rec) != nil || !IsSessionID(rec.SessionID) ||
			slices.ContainsFunc(r.carried, func(c Record) bool { return c.SessionID == rec.SessionID }) {
			continue
		}
		r.carried = append(r.carried, rec)
	}
	return r, nil
}

// Take returns the sessions to resume at this start, once.
func (r *Records) Take() []Record {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.taken {
		return nil
	}
	r.taken = true
	return slices.Clone(r.carried)
}

// Settle drops a session taken to resume: it was resumed, and its terminal
// keeps it now, or it cannot be. A session left unsettled stays for the
// next start.
func (r *Records) Settle(sessionID string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.carried = slices.DeleteFunc(r.carried, func(c Record) bool { return c.SessionID == sessionID })
	r.writeLocked()
}

// Opened notes a terminal opened for rec. An empty rec.SessionID keeps the
// session a scan already saw.
func (r *Records) Opened(terminalID string, rec Record) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ended[terminalID] {
		return
	}
	if rec.SessionID == "" {
		rec.SessionID = r.terms[terminalID].SessionID
	}
	r.terms[terminalID] = rec
	r.writeLocked()
}

// Track notes that the terminal runs sessionID, as the live scan found.
func (r *Records) Track(terminalID, sessionID string) {
	if r == nil || !IsSessionID(sessionID) {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.terms[terminalID]
	if r.ended[terminalID] || ok && rec.SessionID == sessionID {
		return
	}
	rec.SessionID = sessionID
	r.terms[terminalID] = rec
	r.writeLocked()
}

// Ended drops the session of a terminal that ended.
func (r *Records) Ended(terminalID string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ended[terminalID] = true
	if _, ok := r.terms[terminalID]; ok {
		delete(r.terms, terminalID)
		r.writeLocked()
	}
}

// writeLocked writes the file when its content changed, or removes it when
// no session is left. A failure is logged: the next change writes again.
func (r *Records) writeLocked() {
	records := slices.Clone(r.carried)
	for _, rec := range r.terms {
		if rec.SessionID != "" && !slices.ContainsFunc(records, func(c Record) bool { return c.SessionID == rec.SessionID }) {
			records = append(records, rec)
		}
	}
	slices.SortFunc(records, func(a, b Record) int { return cmp.Compare(a.SessionID, b.SessionID) })
	if err := r.write(records); err != nil {
		log.Printf("built-in terminals: %v", err)
	}
}

func (r *Records) write(records []Record) error {
	if len(records) == 0 {
		if r.written == nil {
			return nil
		}
		if err := os.Remove(r.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("pty: remove records: %w", err)
		}
		r.written = nil
		return nil
	}
	data, err := json.Marshal(records)
	if err != nil {
		return fmt.Errorf("pty: encode records: %w", err)
	}
	if string(data) == string(r.written) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(r.path), 0o700); err != nil {
		return fmt.Errorf("pty: records dir: %w", err)
	}
	if err := atomicfile.WriteFile(r.path, data, atomicfile.WithPrivate()); err != nil {
		return fmt.Errorf("pty: write records: %w", err)
	}
	r.written = data
	return nil
}
