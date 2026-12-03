package live

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestClassifyStatus(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name  string
		in    classifyInput
		since time.Duration // now - base
		want  Status
	}{
		{"finished when the process is gone", classifyInput{}, 0, StatusFinished},
		{"errored", classifyInput{alive: true, hasError: true, mtime: base}, 0, StatusErrored},
		{"working on a recent write with CPU", classifyInput{alive: true, mtime: base, cpuPercent: 10}, 5 * time.Second, StatusWorking},
		{"working on high CPU whatever the mtime", classifyInput{alive: true, mtime: base, cpuPercent: 20}, time.Minute, StatusWorking},
		{"idle at exactly 5 percent CPU and an old write", classifyInput{alive: true, mtime: base, cpuPercent: 5}, time.Minute, StatusIdle},
		{"working at 6 percent CPU and a recent write", classifyInput{alive: true, mtime: base, cpuPercent: 6}, 5 * time.Second, StatusWorking},
		{"idle at exactly 15 percent CPU and an old write", classifyInput{alive: true, mtime: base, cpuPercent: 15}, time.Minute, StatusIdle},
		{"working at 16 percent CPU", classifyInput{alive: true, mtime: base, cpuPercent: 16}, time.Minute, StatusWorking},
		{"idle when the write is exactly at the threshold", classifyInput{alive: true, mtime: base, cpuPercent: 10}, workingThreshold, StatusIdle},
		{"waiting on a pending tool with an old write", classifyInput{alive: true, mtime: base, pendingToolUse: true}, time.Minute, StatusWaiting},
		{"working on a pending tool just written (auto-approved)", classifyInput{alive: true, mtime: base, pendingToolUse: true}, approvalSettle - time.Second, StatusWorking},
		{"waiting on a pending tool past the settle time", classifyInput{alive: true, mtime: base, pendingToolUse: true}, approvalSettle + time.Second, StatusWaiting},
		{"waiting when asking for input", classifyInput{alive: true, mtime: base, askingForInput: true}, time.Minute, StatusWaiting},
		{"idle when nothing happens", classifyInput{alive: true, mtime: base}, time.Minute, StatusIdle},
		{"idle without a transcript and low CPU", classifyInput{alive: true}, 0, StatusIdle},
		{"errored beats working", classifyInput{alive: true, hasError: true, cpuPercent: 50, mtime: base}, 0, StatusErrored},
		{"finished beats errored", classifyInput{hasError: true}, 0, StatusFinished},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, classifyStatus(tt.in, base.Add(tt.since)))
		})
	}
}

func TestIsStale(t *testing.T) {
	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name      string
		mtime     time.Time
		threshold time.Duration
		want      bool
	}{
		{"just inside the threshold", now.Add(-89 * time.Minute), 90 * time.Minute, false},
		{"exactly at the threshold", now.Add(-90 * time.Minute), 90 * time.Minute, false},
		{"just past the threshold", now.Add(-91 * time.Minute), 90 * time.Minute, true},
		{"in the future (clock skew)", now.Add(time.Hour), 90 * time.Minute, false},
		{"past a smaller threshold", now.Add(-10 * time.Minute), 5 * time.Minute, true},
		{"inside a larger threshold", now.Add(-10 * time.Minute), 15 * time.Minute, false},
		{"no transcript", time.Time{}, 90 * time.Minute, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isStale(tt.mtime, tt.threshold, now))
		})
	}
}
