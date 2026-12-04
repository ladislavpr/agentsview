//go:build windows

package live

import (
	"context"
	"time"
)

// NewDefaultSource reports no sessions on Windows: discovery needs ps and
// lsof.
func NewDefaultSource(string, BuiltinTerminals, OwnProcesses) Source {
	return noSessions{}
}

type noSessions struct{}

func (noSessions) Scan(context.Context) (Snapshot, error) {
	return Snapshot{Sessions: []Session{}, ScannedAt: time.Now().UTC()}, nil
}
