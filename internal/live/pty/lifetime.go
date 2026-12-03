package pty

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"go.kenn.io/kit/atomicfile"

	"go.kenn.io/agentsview/internal/live"
)

// A pty cannot outlive the server, but a Claude Code session can be
// resumed. At shutdown the server records which sessions run in built-in
// terminals; at the next start it resumes each once, in a new built-in
// terminal, and deletes the record.

// RecordsFileName is the record's file name in the data dir.
const RecordsFileName = "builtin-terminals.json"

// QuitPlan is what stopping the server would cut off.
type QuitPlan struct {
	// Sessions run in built-in terminals that still run.
	Sessions []live.Session
	// MidTurn are the Sessions working or waiting on a question: stopping
	// cuts their turn off, so the user deserves a question first.
	MidTurn []live.Session
}

// PlanQuit picks from a live snapshot the Claude Code sessions whose
// built-in terminal still runs. A session without a Claude Code session ID
// yet cannot be resumed and is left out.
func PlanQuit(snap live.Snapshot, terminalRunning func(id string) bool) QuitPlan {
	var plan QuitPlan
	for _, s := range snap.Sessions {
		if s.Terminal.App != live.TerminalAppBuiltin || !IsSessionID(s.ID) || !terminalRunning(s.Terminal.ID) {
			continue
		}
		plan.Sessions = append(plan.Sessions, s)
		if s.Status == live.StatusWorking || s.Status == live.StatusWaiting {
			plan.MidTurn = append(plan.MidTurn, s)
		}
	}
	return plan
}

type record struct {
	SessionID string `json:"session_id"`
}

// SaveRecords keeps the sessions to resume at the next start in path,
// readable by the owner only, or removes the file when there are none.
func SaveRecords(path string, sessions []live.Session) error {
	if len(sessions) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("pty: remove records: %w", err)
		}
		return nil
	}
	records := make([]record, 0, len(sessions))
	for _, s := range sessions {
		records = append(records, record{SessionID: s.ID})
	}
	data, err := json.Marshal(records)
	if err != nil {
		return fmt.Errorf("pty: encode records: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("pty: records dir: %w", err)
	}
	if err := atomicfile.WriteFile(path, data, atomicfile.WithPrivate()); err != nil {
		return fmt.Errorf("pty: write records: %w", err)
	}
	return nil
}

// TakeRecords returns the recorded session IDs and deletes the record, so a
// resume that fails is not retried at every start. A missing record is no
// sessions; entries that are not session IDs are dropped, and a record that
// is not a list is deleted with an error.
func TakeRecords(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("pty: read records: %w", err)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("pty: remove records: %w", err)
	}
	var raw []jsontext.Value
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("pty: records: %w", err)
	}
	var ids []string
	seen := map[string]bool{}
	for _, item := range raw {
		var r record
		if json.Unmarshal(item, &r) != nil || !IsSessionID(r.SessionID) || seen[r.SessionID] {
			continue
		}
		seen[r.SessionID] = true
		ids = append(ids, r.SessionID)
	}
	return ids, nil
}
