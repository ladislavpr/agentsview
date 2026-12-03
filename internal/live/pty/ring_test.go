package pty

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRing(t *testing.T) {
	tests := []struct {
		name      string
		max       int
		writes    []string
		from      int64
		want      string
		wantStart int64
		wantEnd   int64
	}{
		{name: "empty", max: 4, from: 0, want: "", wantStart: 0, wantEnd: 0},
		{name: "everything kept", max: 8, writes: []string{"ab", "cd"}, from: 0, want: "abcd", wantStart: 0, wantEnd: 4},
		{name: "from an offset", max: 8, writes: []string{"ab", "cd"}, from: 3, want: "d", wantStart: 3, wantEnd: 4},
		{name: "from the end", max: 8, writes: []string{"ab"}, from: 2, want: "", wantStart: 2, wantEnd: 2},
		{name: "past the end", max: 8, writes: []string{"ab"}, from: 9, want: "", wantStart: 2, wantEnd: 2},
		{name: "before the start", max: 8, writes: []string{"ab"}, from: -5, want: "ab", wantStart: 0, wantEnd: 2},
		{name: "oldest dropped", max: 4, writes: []string{"aa", "bb", "cc"}, from: 0, want: "bbcc", wantStart: 2, wantEnd: 6},
		{name: "wraps mid-write", max: 4, writes: []string{"abc", "def"}, from: 0, want: "cdef", wantStart: 2, wantEnd: 6},
		{name: "wrapped, from inside", max: 4, writes: []string{"abc", "def"}, from: 4, want: "ef", wantStart: 4, wantEnd: 6},
		{name: "one write over the size", max: 4, writes: []string{"ab", "cdefgh"}, from: 0, want: "efgh", wantStart: 4, wantEnd: 8},
		{name: "exactly full", max: 4, writes: []string{"abcd"}, from: 1, want: "bcd", wantStart: 1, wantEnd: 4},
		{name: "many small writes", max: 3, writes: []string{"a", "b", "c", "d", "e"}, from: 0, want: "cde", wantStart: 2, wantEnd: 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRing(tt.max)
			for _, w := range tt.writes {
				r.write([]byte(w))
			}
			got, start := r.from(tt.from)
			assert.Equal(t, tt.want, string(got))
			assert.Equal(t, tt.wantStart, start)
			assert.Equal(t, tt.wantEnd, r.end)
		})
	}
}
