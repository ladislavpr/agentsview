package live

import "time"

const (
	// workingThreshold is how recent a transcript write must be for moderate
	// CPU use to count as working.
	workingThreshold = 10 * time.Second
	// approvalSettle is how long a pending tool call may sit before the
	// session counts as waiting for approval rather than auto-running it.
	approvalSettle = 3 * time.Second
	// recentActivity overrides orphan detection: a session with transcript
	// activity this recent is clearly not abandoned.
	recentActivity = 60 * time.Second
	// DefaultStaleAfter is how long a transcript may stay unchanged before
	// its session counts as stale.
	DefaultStaleAfter = 90 * time.Minute
)

// classifyInput is what the heuristic status classifier looks at.
type classifyInput struct {
	alive          bool
	mtime          time.Time // zero when the session has no transcript
	cpuPercent     float64
	hasError       bool
	askingForInput bool
	pendingToolUse bool
}

// classifyStatus guesses a status for a session without a registry status.
func classifyStatus(in classifyInput, now time.Time) Status {
	if !in.alive {
		return StatusFinished
	}
	if in.hasError {
		return StatusErrored
	}
	var age time.Duration
	if in.mtime.IsZero() {
		age = now.Sub(time.Unix(0, 0))
	} else {
		age = now.Sub(in.mtime)
	}
	recentWrite := age < workingThreshold
	cpuActive := in.cpuPercent > 5
	// High CPU means Claude is working whatever the transcript says, e.g.
	// right after the user answered a permission prompt and before the
	// result reaches the transcript.
	if (recentWrite && cpuActive) || in.cpuPercent > 15 {
		return StatusWorking
	}
	// A tool call without a result: while the transcript was written very
	// recently the tool is likely running on its own; once it has settled
	// the CLI is paused on a permission prompt.
	if in.pendingToolUse {
		if age > approvalSettle {
			return StatusWaiting
		}
		return StatusWorking
	}
	if in.askingForInput {
		return StatusWaiting
	}
	return StatusIdle
}

// isStale reports whether a transcript last changed more than threshold
// ago. A modification time in the future (clock skew) is not stale.
func isStale(mtime time.Time, threshold time.Duration, now time.Time) bool {
	if mtime.IsZero() {
		return false
	}
	elapsed := now.Sub(mtime)
	if elapsed < 0 {
		return false
	}
	return elapsed > threshold
}
