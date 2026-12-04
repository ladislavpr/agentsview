package lifecycle

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	idA = "11111111-2222-3333-4444-555555555555"
	idB = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
)

func TestMetaStoreSetAndClear(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	store := NewMetaStore(dir)
	ctx := t.Context()

	meta, err := store.Set(ctx, idA, MetaUpdate{Title: new("  Login fix "), Description: new("Fixes the redirect")})
	require.NoError(t, err)
	assert.Equal(t, Meta{Title: "Login fix", Description: "Fixes the redirect"}, meta)

	meta, err = store.Set(ctx, idA, MetaUpdate{Description: new("")})
	require.NoError(t, err)
	assert.Equal(t, Meta{Title: "Login fix"}, meta, "nil keeps the title, empty clears the description")

	_, err = store.Set(ctx, idB, MetaUpdate{Title: new("Other")})
	require.NoError(t, err)

	data, err := os.ReadFile(filepath.Join(dir, "live-meta.json"))
	require.NoError(t, err)
	assert.JSONEq(t, `{"`+idA+`":{"title":"Login fix"},"`+idB+`":{"title":"Other"}}`, string(data))

	_, err = store.Set(ctx, idA, MetaUpdate{Title: new(" ")})
	require.NoError(t, err)
	all, err := NewMetaStore(dir).All(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]Meta{idB: {Title: "Other"}}, all, "a session without overrides leaves the file")
}

func TestMetaStoreFileIsPrivate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "live-meta.json")
	require.NoError(t, os.WriteFile(path, []byte("{}"), 0o644))

	_, err := NewMetaStore(dir).Set(t.Context(), idA, MetaUpdate{Title: new("x")})
	require.NoError(t, err)

	info, err := os.Stat(path)
	require.NoError(t, err)
	if os.PathSeparator == '/' {
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, 1, "no temporary file is left behind")
}

func TestMetaStoreRejects(t *testing.T) {
	for _, tt := range []struct {
		name string
		id   string
		u    MetaUpdate
		want error
	}{
		{"pid session ID", "pid-123", MetaUpdate{Title: new("x")}, ErrInvalidSessionID},
		{"path as ID", "../../etc/passwd", MetaUpdate{Title: new("x")}, ErrInvalidSessionID},
		{"newline in title", idA, MetaUpdate{Title: new("a\nb")}, ErrInvalidMeta},
		{"escape in description", idA, MetaUpdate{Description: new("a\x1b[2Jb")}, ErrInvalidMeta},
		{"bidirectional override", idA, MetaUpdate{Title: new("abc\u202edef")}, ErrInvalidMeta},
		{"line separator", idA, MetaUpdate{Title: new("a\u2028b")}, ErrInvalidMeta},
		{"invalid UTF-8", idA, MetaUpdate{Title: new("a\xffb")}, ErrInvalidMeta},
		{"title too long", idA, MetaUpdate{Title: new(strings.Repeat("é", maxTitleRunes+1))}, ErrInvalidMeta},
		{"description too long", idA, MetaUpdate{Description: new(strings.Repeat("d", maxDescriptionRunes+1))}, ErrInvalidMeta},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			_, err := NewMetaStore(dir).Set(t.Context(), tt.id, tt.u)
			require.ErrorIs(t, err, tt.want)
			assert.NoFileExists(t, filepath.Join(dir, "live-meta.json"))
		})
	}

	meta, err := NewMetaStore(t.TempDir()).Set(t.Context(), idA, MetaUpdate{Title: new(strings.Repeat("é", maxTitleRunes))})
	require.NoError(t, err, "the limit counts characters")
	assert.Len(t, []rune(meta.Title), maxTitleRunes)
}

func TestMetaStoreLeavesUnreadableFileAlone(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "live-meta.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"broken":`), 0o600))
	store := NewMetaStore(dir)

	_, err := store.Set(t.Context(), idA, MetaUpdate{Title: new("x")})
	require.ErrorIs(t, err, ErrMetaUnreadable)
	_, err = store.All(t.Context())
	require.ErrorIs(t, err, ErrMetaUnreadable)

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, `{"broken":`, string(data))
}

func TestMetaStoreSeesOutsideChanges(t *testing.T) {
	dir := t.TempDir()
	store := NewMetaStore(dir)
	_, err := store.Set(t.Context(), idA, MetaUpdate{Title: new("mine")})
	require.NoError(t, err)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "live-meta.json"), []byte(`{"`+idB+`":{"title":"restored from a backup"}}`), 0o600))

	all, err := store.All(t.Context())
	require.NoError(t, err)
	assert.Equal(t, map[string]Meta{idB: {Title: "restored from a backup"}}, all)
}

func TestMetaStoreCapsEntries(t *testing.T) {
	dir := t.TempDir()
	store := NewMetaStore(dir)
	store.loaded, store.size = true, -1
	store.entries = map[string]Meta{}
	for i := range maxMetaEntries {
		store.entries[strings.Replace(idA, "11111111", padHex(i), 1)] = Meta{Title: "t"}
	}
	require.NoError(t, store.write(store.entries))

	_, err := store.Set(t.Context(), idB, MetaUpdate{Title: new("one more")})
	require.ErrorIs(t, err, ErrTooManyOverrides)
	_, err = store.Set(t.Context(), strings.Replace(idA, "11111111", padHex(7), 1), MetaUpdate{Title: new("changed")})
	require.NoError(t, err, "an existing entry can still change")

	result, err := store.Import(t.Context(), map[string]Meta{idB: {Title: "imported"}}, true)
	require.NoError(t, err)
	assert.Equal(t, MetaImport{Full: 1}, result, "an import adds no more either")
}

func padHex(i int) string {
	const digits = "0123456789abcdef"
	b := []byte("00000000")
	for j := 7; j >= 0 && i > 0; j-- {
		b[j] = digits[i%16]
		i /= 16
	}
	return string(b)
}

func TestMetaStoreConcurrentSets(t *testing.T) {
	dir := t.TempDir()
	store := NewMetaStore(dir)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			id := strings.Replace(idA, "11111111", padHex(i), 1)
			_, err := store.Set(t.Context(), id, MetaUpdate{Title: new("t")})
			assert.NoError(t, err)
		})
	}
	wg.Wait()

	all, err := NewMetaStore(dir).All(t.Context())
	require.NoError(t, err)
	assert.Len(t, all, 20)
}

func TestMetaStoreHonoursCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := NewMetaStore(t.TempDir()).Set(ctx, idA, MetaUpdate{Title: new("x")})
	require.ErrorIs(t, err, context.Canceled)
}

func TestMetaStoreImportKeepsExistingOverrides(t *testing.T) {
	const idC = "cccccccc-0000-4000-8000-000000000003"
	dir := t.TempDir()
	store := NewMetaStore(dir)
	_, err := store.Set(t.Context(), idA, MetaUpdate{Title: new("mine")})
	require.NoError(t, err)
	entries := map[string]Meta{
		idA:                                    {Title: "theirs", Description: "theirs too"},
		idB:                                    {Title: "  imported  ", Description: "why"},
		idC:                                    {Title: " "},
		"pid-12":                               {Title: "not a session ID"},
		"dddddddd-0000-4000-8000-000000000004": {Title: "bell\a"},
	}

	planned, err := store.Import(t.Context(), entries, false)
	require.NoError(t, err)
	want := MetaImport{Added: 1, Existing: 1, Invalid: 2}
	assert.Equal(t, want, planned)
	all, err := NewMetaStore(dir).All(t.Context())
	require.NoError(t, err)
	assert.Equal(t, map[string]Meta{idA: {Title: "mine"}}, all, "counting writes nothing")

	done, err := store.Import(t.Context(), entries, true)
	require.NoError(t, err)
	assert.Equal(t, want, done)
	all, err = NewMetaStore(dir).All(t.Context())
	require.NoError(t, err)
	assert.Equal(t, map[string]Meta{idA: {Title: "mine"}, idB: {Title: "imported", Description: "why"}}, all)

	again, err := store.Import(t.Context(), entries, true)
	require.NoError(t, err)
	assert.Equal(t, MetaImport{Existing: 2, Invalid: 2}, again, "a second import adds nothing")
}

func TestMetaStoreImportLeavesUnreadableFileAlone(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "live-meta.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"broken":`), 0o600))

	_, err := NewMetaStore(dir).Import(t.Context(), map[string]Meta{idA: {Title: "x"}}, true)
	require.ErrorIs(t, err, ErrMetaUnreadable)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, `{"broken":`, string(data))
}
