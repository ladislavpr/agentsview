//go:build unix

package lifecycle

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeCLI writes an executable shell script standing in for claude.
func fakeCLI(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "claude")
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700))
	return path
}

func TestExecPrintRunnerPassesInputOnStdin(t *testing.T) {
	bin := fakeCLI(t, `input=$(cat); printf '{"is_error":false,"result":"%s|%s","structured_output":{"n":1}}' "$input" "$#"`)
	r := &ExecPrintRunner{Bin: bin}

	out, err := r.RunPrint(t.Context(), []string{"-p", "--tools", ""}, "hello")

	require.NoError(t, err)
	assert.JSONEq(t, `{"is_error":false,"result":"hello|3","structured_output":{"n":1}}`, string(out))
	assert.Empty(t, r.Running())
}

func TestExecPrintRunnerDropsInheritedVariables(t *testing.T) {
	t.Setenv("CLAUDECODE", "1")
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "cli")
	t.Setenv("AGENTSVIEW_AUTH_TOKEN", "secret")
	t.Setenv("LIFECYCLE_TEST_KEEP", "kept")
	// The run starts in the temporary folder, which TMPDIR names.
	tmp := tempRoot(t)
	t.Setenv("TMPDIR", tmp)
	bin := fakeCLI(t, `printf '%s|%s|%s|%s|%s' "${CLAUDECODE:-unset}" "${CLAUDE_CODE_ENTRYPOINT:-unset}" "${AGENTSVIEW_AUTH_TOKEN:-unset}" "$LIFECYCLE_TEST_KEEP" "$(pwd -P)"`)

	out, err := (&ExecPrintRunner{Bin: bin}).RunPrint(t.Context(), nil, "")

	require.NoError(t, err)
	assert.Equal(t, "unset|unset|unset|kept|"+tmp, string(out))
}

func TestExecPrintRunnerReportsFailures(t *testing.T) {
	failing := fakeCLI(t, `cat >/dev/null; echo '{"is_error":true,"result":"Not logged in"}'; exit 1`)
	out, err := (&ExecPrintRunner{Bin: failing}).RunPrint(t.Context(), nil, "")
	require.EqualError(t, err, "claude -p exited with 1: no output")
	_, parseErr := parsePrintOutput(out)
	require.EqualError(t, parseErr, "claude -p failed: Not logged in", "the JSON error is still read")

	garbage := fakeCLI(t, `cat >/dev/null; echo 'oops' >&2; exit 3`)
	_, err = (&ExecPrintRunner{Bin: garbage}).RunPrint(t.Context(), nil, "")
	require.EqualError(t, err, "claude -p exited with 3: oops")

	early := fakeCLI(t, `exit 1`)
	_, err = (&ExecPrintRunner{Bin: early}).RunPrint(t.Context(), nil, strings.Repeat("x", 4<<20))
	require.Error(t, err, "a child that exits without reading its input")

	_, err = (&ExecPrintRunner{Bin: filepath.Join(t.TempDir(), "missing")}).RunPrint(t.Context(), nil, "x")
	require.Error(t, err)
}

func TestExecPrintRunnerEndsARunThatHangs(t *testing.T) {
	bin := fakeCLI(t, `exec sleep 30`)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	started := time.Now()

	_, err := (&ExecPrintRunner{Bin: bin}).RunPrint(ctx, nil, "")

	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(started), 10*time.Second)
}
