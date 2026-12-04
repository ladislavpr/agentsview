package work

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// readChunkBytes is how much of a transcript one read takes.
const readChunkBytes = 1 << 20

// maxLineBytes bounds a transcript line kept while it is incomplete: the
// rest of a longer one (a huge tool output, never a tool call worth
// reading) is skipped up to the next newline.
const maxLineBytes = 8 << 20

// transcripts reads what sessions worked on from their transcripts. Each
// file is read incrementally: the first call scans it once, later calls
// only the bytes appended since. A line not yet complete waits for the
// next call.
type transcripts struct {
	home string

	mu    sync.Mutex
	files map[string]*transcriptFile
}

type transcriptFile struct {
	// mu serializes reads of one file, so overlapping calls never scan the
	// same bytes twice.
	mu     sync.Mutex
	offset int64
	// rest is the start of a line not yet complete.
	rest []byte
	// skipping is set while the rest of a line past maxLineBytes is
	// skipped.
	skipping bool
	state    *scanState
}

func newTranscripts(home string) *transcripts {
	return &transcripts{home: home, files: map[string]*transcriptFile{}}
}

// read returns what the session worked on, in its transcript and in its
// subagents' transcripts.
func (t *transcripts) read(ctx context.Context, path, cwd string) (transcriptWork, error) {
	paths := append([]string{path}, subagentFiles(path)...)
	states := make([]*scanState, 0, len(paths))
	for i, p := range paths {
		state, err := t.scanNewBytes(ctx, p, cwd)
		if err != nil {
			if i == 0 || ctx.Err() != nil {
				return transcriptWork{}, err
			}
			// A subagent transcript that vanished in between: skip it.
			continue
		}
		states = append(states, state)
	}
	return mergeWork(states), nil
}

// subagentDir is where the subagents of the session with this transcript
// write theirs: <session id>/subagents/ next to it.
func subagentDir(path string) string {
	return filepath.Join(strings.TrimSuffix(path, ".jsonl"), "subagents")
}

func subagentFiles(path string) []string {
	dir := subagentDir(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

func (t *transcripts) file(path string) *transcriptFile {
	t.mu.Lock()
	defer t.mu.Unlock()
	f, ok := t.files[path]
	if !ok {
		f = &transcriptFile{state: newScanState(t.home)}
		t.files[path] = f
	}
	return f
}

func (t *transcripts) scanNewBytes(ctx context.Context, path, cwd string) (*scanState, error) {
	f := t.file(path)
	f.mu.Lock()
	defer f.mu.Unlock()

	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	size := info.Size()
	if size < f.offset {
		// Rewritten shorter than what was read: start over.
		f.offset, f.rest, f.skipping, f.state = 0, nil, false, newScanState(t.home)
	}
	if size == f.offset {
		return f.state.snapshot(), nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	buf := make([]byte, min(readChunkBytes, size-f.offset))
	for f.offset < size {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, err := file.ReadAt(buf[:min(int64(len(buf)), size-f.offset)], f.offset)
		if n == 0 {
			if err != nil && !errors.Is(err, io.EOF) {
				return nil, err
			}
			break
		}
		f.offset += int64(n)
		data := buf[:n]
		if f.skipping {
			i := bytes.IndexByte(data, '\n')
			if i < 0 {
				continue
			}
			data, f.skipping = data[i+1:], false
		}
		// A '\n' byte never occurs inside a multi-byte UTF-8 character, so
		// a character split between reads stays whole in the kept rest.
		// Lines are scanned where they lie in buf; only a line split
		// between reads is put together in rest, which grows by appending.
		for {
			i := bytes.IndexByte(data, '\n')
			if i < 0 {
				break
			}
			line := data[:i]
			if len(f.rest) > 0 {
				f.rest = append(f.rest, line...)
				line = f.rest
			}
			f.state.scan(line, cwd)
			f.rest = f.rest[:0]
			data = data[i+1:]
		}
		if len(f.rest)+len(data) > maxLineBytes {
			f.rest, f.skipping = nil, true
		} else {
			f.rest = append(f.rest, data...)
		}
	}
	if cap(f.rest) > readChunkBytes {
		// Keep no long line's buffer between reads.
		f.rest = slices.Clone(f.rest)
	}
	return f.state.snapshot(), nil
}

// prune forgets transcripts, and their subagents', that no live session
// uses.
func (t *transcripts) prune(livePaths []string) {
	live := map[string]bool{}
	var liveDirs []string
	for _, p := range livePaths {
		live[p] = true
		liveDirs = append(liveDirs, strings.TrimSuffix(p, ".jsonl")+string(filepath.Separator))
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for path := range t.files {
		if live[path] {
			continue
		}
		kept := false
		for _, d := range liveDirs {
			if strings.HasPrefix(path, d) {
				kept = true
				break
			}
		}
		if !kept {
			delete(t.files, path)
		}
	}
}
