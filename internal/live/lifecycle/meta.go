package lifecycle

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"go.kenn.io/kit/atomicfile"
)

var (
	// ErrInvalidSessionID reports an ID that is not a Claude Code session
	// ID; overrides are kept only for those.
	ErrInvalidSessionID = errors.New("not a Claude Code session ID")
	// ErrInvalidMeta reports a title or description that is too long or
	// holds control characters.
	ErrInvalidMeta = fmt.Errorf("titles hold at most %d and descriptions %d characters, without control characters",
		maxTitleRunes, maxDescriptionRunes)
	// ErrTooManyOverrides reports a full override file.
	ErrTooManyOverrides = fmt.Errorf("at most %d sessions can have overrides", maxMetaEntries)
	// ErrMetaUnreadable reports an override file that cannot be read or
	// parsed; it is left as it is rather than overwritten.
	ErrMetaUnreadable = errors.New("the session overrides file cannot be read")

	// errSaveMeta reports a failed write; the cause is left out, since
	// its message names the file.
	errSaveMeta = errors.New("the session overrides could not be saved")
)

const (
	metaFileName        = "live-meta.json"
	maxTitleRunes       = 200
	maxDescriptionRunes = 2000
	maxMetaEntries      = 10_000
	maxMetaFileBytes    = 8 << 20
)

// sessionUUID is a Claude Code session ID as Claude Code writes it.
var sessionUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Meta is what the user set for a session in place of what discovery
// found.
type Meta struct {
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
}

// MetaUpdate changes a session's overrides: nil keeps a field, "" clears
// it. Values are trimmed.
type MetaUpdate struct {
	Title       *string `json:"title,omitempty"`
	Description *string `json:"description,omitempty"`
}

// MetaStore keeps title and description overrides per session ID in
// <data dir>/live-meta.json (mode 0600). Writes replace the file
// atomically; one store per file, its methods safe for concurrent use.
type MetaStore struct {
	path string

	mu      sync.Mutex
	loaded  bool
	size    int64
	mtime   time.Time
	entries map[string]Meta
}

// NewMetaStore returns the store of dataDir.
func NewMetaStore(dataDir string) *MetaStore {
	return &MetaStore{path: filepath.Join(dataDir, metaFileName)}
}

// All returns every session's overrides.
func (m *MetaStore) All(ctx context.Context) (map[string]Meta, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.load(); err != nil {
		return nil, err
	}
	return maps.Clone(m.entries), nil
}

// Set applies an update to a session's overrides and returns them. A
// session left without overrides is dropped from the file.
func (m *MetaStore) Set(ctx context.Context, id string, u MetaUpdate) (Meta, error) {
	if err := ctx.Err(); err != nil {
		return Meta{}, err
	}
	if !sessionUUID.MatchString(id) {
		return Meta{}, ErrInvalidSessionID
	}
	title, okTitle := cleanMeta(u.Title, maxTitleRunes)
	description, okDescription := cleanMeta(u.Description, maxDescriptionRunes)
	if !okTitle || !okDescription {
		return Meta{}, ErrInvalidMeta
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.load(); err != nil {
		return Meta{}, err
	}
	entry, existed := m.entries[id]
	if title != nil {
		entry.Title = *title
	}
	if description != nil {
		entry.Description = *description
	}
	next := maps.Clone(m.entries)
	if next == nil {
		next = map[string]Meta{}
	}
	if entry == (Meta{}) {
		delete(next, id)
	} else {
		if !existed && len(next) >= maxMetaEntries {
			return Meta{}, ErrTooManyOverrides
		}
		next[id] = entry
	}
	if err := m.write(next); err != nil {
		return Meta{}, err
	}
	return entry, nil
}

// MetaImport tells what an import of overrides did, or would do.
type MetaImport struct {
	// Added counts the sessions whose overrides were added.
	Added int
	// Existing counts sessions left out because they have overrides
	// already: those win.
	Existing int
	// Invalid counts entries left out for an ID that is not a Claude Code
	// session's, or a title or description Set would refuse.
	Invalid int
	// Full counts entries left out because the file holds the most
	// sessions it can.
	Full int
}

// Import adds overrides for the sessions that have none yet, in one
// write; with write false it only counts what it would do. Values are
// checked and trimmed as Set does; an entry left empty is skipped.
func (m *MetaStore) Import(ctx context.Context, entries map[string]Meta, write bool) (MetaImport, error) {
	if err := ctx.Err(); err != nil {
		return MetaImport{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.load(); err != nil {
		return MetaImport{}, err
	}
	next := maps.Clone(m.entries)
	if next == nil {
		next = map[string]Meta{}
	}
	var result MetaImport
	// In ID order, so a full file keeps the same ones each time.
	for _, id := range slices.Sorted(maps.Keys(entries)) {
		e := entries[id]
		title, okTitle := cleanMeta(&e.Title, maxTitleRunes)
		description, okDescription := cleanMeta(&e.Description, maxDescriptionRunes)
		if !sessionUUID.MatchString(id) || !okTitle || !okDescription {
			result.Invalid++
			continue
		}
		entry := Meta{Title: *title, Description: *description}
		switch _, exists := next[id]; {
		case entry == (Meta{}):
		case exists:
			result.Existing++
		case len(next) >= maxMetaEntries:
			result.Full++
		default:
			next[id] = entry
			result.Added++
		}
	}
	if write && result.Added > 0 {
		if err := m.write(next); err != nil {
			return MetaImport{}, err
		}
	}
	return result, nil
}

// cleanMeta trims a field of an update and checks it; nil stays nil.
func cleanMeta(value *string, limit int) (*string, bool) {
	if value == nil {
		return nil, true
	}
	v := strings.TrimSpace(*value)
	if !utf8.ValidString(v) || utf8.RuneCountInString(v) > limit {
		return nil, false
	}
	for _, r := range v {
		// Control characters act on terminals and logs; line separators
		// and bidirectional overrides can fake or hide text.
		if unicode.In(r, unicode.Cc, unicode.Zl, unicode.Zp) || r >= 0x202A && r <= 0x202E || r >= 0x2066 && r <= 0x2069 {
			return nil, false
		}
	}
	return &v, true
}

// load reads the file when it changed since the last read. A missing file
// holds no overrides.
func (m *MetaStore) load() error {
	info, err := os.Stat(m.path)
	if errors.Is(err, fs.ErrNotExist) {
		m.entries, m.loaded, m.size, m.mtime = map[string]Meta{}, true, -1, time.Time{}
		return nil
	}
	if err != nil {
		return ErrMetaUnreadable
	}
	if m.loaded && info.Size() == m.size && info.ModTime().Equal(m.mtime) {
		return nil
	}
	if info.Size() > maxMetaFileBytes {
		return ErrMetaUnreadable
	}
	data, err := os.ReadFile(m.path)
	if err != nil {
		return ErrMetaUnreadable
	}
	entries := map[string]Meta{}
	if err := json.Unmarshal(data, &entries); err != nil {
		return ErrMetaUnreadable
	}
	m.entries, m.loaded, m.size, m.mtime = entries, true, info.Size(), info.ModTime()
	return nil
}

// write replaces the file with entries atomically (staged, synced, renamed
// over it), private to the user: a crash leaves the old file or the new
// one, never part of one.
func (m *MetaStore) write(entries map[string]Meta) error {
	if err := os.MkdirAll(filepath.Dir(m.path), 0o700); err != nil {
		return errSaveMeta
	}
	data, err := json.Marshal(entries, json.Deterministic(true), jsontext.Multiline(true))
	if err != nil {
		return errSaveMeta
	}
	if err := atomicfile.WriteFile(m.path, data, atomicfile.WithPrivate()); err != nil {
		// The new content may be visible already: read it again next time.
		m.loaded = false
		return errSaveMeta
	}
	m.entries = entries
	if info, err := os.Stat(m.path); err == nil {
		m.size, m.mtime = info.Size(), info.ModTime()
	} else {
		m.loaded = false
	}
	return nil
}
