package lifecycle

import (
	"context"
	"os"
	"os/exec"

	gitenv "go.kenn.io/kit/git/env"
)

// execRunner runs a real command and returns its standard output. The
// command runs without the server's GIT_* variables: a server started from
// a git hook or inside another repository's environment would otherwise
// point every git call (GIT_DIR, GIT_WORK_TREE) at that repository.
func execRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = gitenv.StripAll(os.Environ())
	return cmd.Output()
}
