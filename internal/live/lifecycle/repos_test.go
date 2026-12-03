package lifecycle

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mkRepo makes dir look like a checkout: a .git folder, or a .git file as
// a linked worktree has.
func mkRepo(t *testing.T, dir string, gitFile bool) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	if gitFile {
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: /elsewhere\n"), 0o600))
		return
	}
	require.NoError(t, os.Mkdir(filepath.Join(dir, ".git"), 0o755))
}

func TestRootsList(t *testing.T) {
	root := tempRoot(t)
	mkRepo(t, filepath.Join(root, "Zeta"), false)
	mkRepo(t, filepath.Join(root, "alpha"), false)
	mkRepo(t, filepath.Join(root, "alpha-feature"), true)
	mkRepo(t, filepath.Join(root, "group", "beta"), false)
	mkRepo(t, filepath.Join(root, "group", "deeper", "gamma"), false) // two levels down
	mkRepo(t, filepath.Join(root, "group", ".hidden"), false)
	mkRepo(t, filepath.Join(root, ".dotfiles"), false)
	require.NoError(t, os.MkdirAll(filepath.Join(root, "notes"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "file.txt"), nil, 0o600))
	// A repository inside a repository is not looked for.
	mkRepo(t, filepath.Join(root, "alpha", "vendored"), false)

	other := tempRoot(t)
	mkRepo(t, filepath.Join(other, "delta"), false)
	require.NoError(t, os.Symlink(filepath.Join(root, "group"), filepath.Join(other, "linked")))

	roots, err := NewRoots([]string{root, other, root}, "", "/home/none")
	require.NoError(t, err)
	repos, err := roots.List(t.Context())
	require.NoError(t, err)

	assert.Equal(t, []Repo{
		{Name: "alpha", Path: filepath.Join(root, "alpha")},
		{Name: "alpha-feature", Path: filepath.Join(root, "alpha-feature")},
		{Name: "delta", Path: filepath.Join(other, "delta")},
		{Name: "group/beta", Path: filepath.Join(root, "group", "beta")},
		{Name: "linked/beta", Path: filepath.Join(other, "linked", "beta")},
		{Name: "Zeta", Path: filepath.Join(root, "Zeta")},
	}, repos)
}

func TestRootsListWithoutRoots(t *testing.T) {
	roots, err := NewRoots([]string{"", "  "}, "", "/home/me")
	require.NoError(t, err)
	_, err = roots.List(t.Context())
	assert.ErrorIs(t, err, ErrNoRoots)
}

func TestRootsListSkipsMissingRoot(t *testing.T) {
	root := tempRoot(t)
	mkRepo(t, filepath.Join(root, "alpha"), false)
	roots, err := NewRoots([]string{filepath.Join(root, "gone"), root}, "", "/home/me")
	require.NoError(t, err)
	repos, err := roots.List(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []Repo{{Name: "alpha", Path: filepath.Join(root, "alpha")}}, repos)
}

func TestExpandHome(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{"~", "/home/me"},
		{"~/Code", "/home/me/Code"},
		{"~/Code/../x", "/home/me/x"},
		{"~other/Code", "~other/Code"},
		{"/abs/~/x", "/abs/~/x"},
		{"rel", "rel"},
	} {
		assert.Equal(t, tt.want, ExpandHome(tt.in, "/home/me"), tt.in)
	}
}

func TestNewRoots(t *testing.T) {
	roots, err := NewRoots([]string{"~/Code", "/srv/repos/"}, "~/worktrees", "/home/me")
	require.NoError(t, err)
	assert.Equal(t, []string{"/home/me/Code", "/srv/repos"}, roots.roots)
	assert.Equal(t, "/home/me/worktrees", roots.base)

	_, err = NewRoots([]string{"Code"}, "", "/home/me")
	require.Error(t, err)
	_, err = NewRoots([]string{"/srv"}, "worktrees", "/home/me")
	require.Error(t, err)
}

func TestWithin(t *testing.T) {
	for _, tt := range []struct {
		path, dir string
		orEqual   bool
		want      bool
	}{
		{"/a/b/c", "/a/b", false, true},
		{"/a/b", "/a/b", false, false},
		{"/a/b", "/a/b", true, true},
		{"/a/bc", "/a/b", true, false},
		{"/a", "/a/b", true, false},
		{"/a/..b", "/a", false, true},
		{"/x/y", "/a/b", true, false},
	} {
		assert.Equal(t, tt.want, within(tt.path, tt.dir, tt.orEqual), "%s in %s", tt.path, tt.dir)
	}
}

func TestCanonicalOfMissingPath(t *testing.T) {
	root := tempRoot(t)
	link := filepath.Join(tempRoot(t), "link")
	require.NoError(t, os.Symlink(root, link))

	assert.Equal(t, filepath.Join(root, "gone", "deeper"), canonical(filepath.Join(link, "gone", "deeper")))
	assert.Equal(t, root, canonical(link+"/"))
}
