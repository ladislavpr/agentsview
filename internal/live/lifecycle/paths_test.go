package lifecycle

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
