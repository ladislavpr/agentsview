package lifecycle

import (
	"context"
	"os/exec"
)

// execRunner runs a real command and returns its standard output.
func execRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}
