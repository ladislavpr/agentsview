package lifecycle

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExecRunnerIgnoresInheritedGitRepository(t *testing.T) {
	isolateGit(t)
	root := tempRoot(t)
	repo := initRepo(t, filepath.Join(root, "app"))
	decoy := initRepo(t, filepath.Join(root, "decoy"))
	t.Setenv("GIT_DIR", filepath.Join(decoy, ".git"))
	t.Setenv("GIT_WORK_TREE", decoy)
	// The runner drops GIT_CONFIG_GLOBAL too: keep the user's own
	// configuration out through HOME.
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", root)

	out, err := execRunner(t.Context(), "git", "-C", repo, "rev-parse", "--show-toplevel")

	require.NoError(t, err)
	assert.Equal(t, repo, strings.TrimSpace(string(out)))
}
