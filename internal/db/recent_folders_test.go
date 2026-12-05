package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRecentFoldersListsEachFolderOnceByLatestActivity(t *testing.T) {
	d := testDB(t)
	at := func(cwd, ended string) func(*Session) {
		return func(s *Session) { s.Cwd, s.EndedAt = cwd, &ended }
	}
	insertSession(t, d, "a1", "shop", at("/work/shop", "2026-11-01T10:00:00Z"))
	insertSession(t, d, "b1", "api", at("/work/api", "2026-11-02T10:00:00Z"))
	insertSession(t, d, "a2", "shop", at("/work/shop", "2026-11-03T10:00:00Z"))
	insertSession(t, d, "c1", "docs", at("/work/docs", "2026-10-01T10:00:00Z"))
	insertSession(t, d, "none", "misc", func(s *Session) { s.Cwd = "" })
	insertSession(t, d, "gone", "old", at("/work/old", "2026-12-01T10:00:00Z"))
	require.NoError(t, d.SoftDeleteSession(t.Context(), "gone"))

	got, err := d.RecentFolders(t.Context(), 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"/work/shop", "/work/api"}, got)

	all, err := d.RecentFolders(t.Context(), 10)
	require.NoError(t, err)
	assert.Equal(t, []string{"/work/shop", "/work/api", "/work/docs"}, all)
}
