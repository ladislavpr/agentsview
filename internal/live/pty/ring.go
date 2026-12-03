package pty

// ring keeps the newest output of a terminal, up to a fixed size, and
// numbers every byte by its offset since the terminal started, so a client
// that reattaches asks for what follows the last byte it has.
type ring struct {
	max  int
	buf  []byte // allocated on the first write; circular once full
	head int    // index in buf of the oldest kept byte
	n    int    // bytes kept
	end  int64  // offset just after the newest byte
}

func newRing(maxBytes int) *ring {
	return &ring{max: maxBytes}
}

// start is the offset of the oldest kept byte.
func (r *ring) start() int64 {
	return r.end - int64(r.n)
}

func (r *ring) write(p []byte) {
	r.end += int64(len(p))
	if len(p) >= r.max {
		if r.buf == nil {
			r.buf = make([]byte, r.max)
		}
		copy(r.buf, p[len(p)-r.max:])
		r.head, r.n = 0, r.max
		return
	}
	if r.buf == nil {
		r.buf = make([]byte, r.max)
	}
	pos := (r.head + r.n) % r.max
	copied := copy(r.buf[pos:], p)
	copy(r.buf, p[copied:])
	r.n += len(p)
	if r.n > r.max {
		r.head = (r.head + r.n - r.max) % r.max
		r.n = r.max
	}
}

// from returns a copy of the kept output from offset off on, and the offset
// of its first byte. An offset before the oldest kept byte returns all that
// is kept; one past the end returns nothing.
func (r *ring) from(off int64) ([]byte, int64) {
	off = min(max(off, r.start()), r.end)
	skip := int(off - r.start())
	out := make([]byte, r.n-skip)
	first := (r.head + skip) % max(r.max, 1)
	copied := copy(out, r.buf[first:min(first+len(out), len(r.buf))])
	copy(out[copied:], r.buf)
	return out, off
}
