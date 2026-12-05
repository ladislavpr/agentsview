package work

import (
	"context"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// testHome is the home folder "~" means in tests' transcripts.
const testHome = "/home/tester"

// fakeGit answers the git calls this package makes from fixed repos and
// records each call as "dir: args".
type fakeGit struct {
	mu sync.Mutex
	// roots are the repo roots; a directory under one is in that repo.
	roots []string
	// branches maps a root to its checked-out branch; "now-branch" when
	// missing.
	branches map[string]string
	// counts maps a ref to `rev-list --count ref..branch`; a missing ref
	// fails.
	counts map[string]int
	// status maps a root to its `git status --porcelain -z
	// --ignore-submodules=dirty --no-renames` entries.
	status map[string][]string
	// contains lists "commit branch" pairs where the branch contains the
	// commit (`merge-base --is-ancestor`).
	contains []string
	calls    []string
}

func (f *fakeGit) run(_ context.Context, dir string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	// Every git call must keep the repo's config from running programs
	// (core.fsmonitor) and its locks free.
	cmd, safe := strings.CutPrefix(strings.Join(args, " "),
		"-c core.fsmonitor=false -c safe.bareRepository=explicit --no-optional-locks ")
	if !safe {
		return nil, errors.New("git call without the safety options: " + strings.Join(args, " "))
	}
	f.calls = append(f.calls, dir+": "+cmd)
	root := ""
	for _, r := range f.roots {
		if underDir(dir, r) && len(r) > len(root) {
			root = r
		}
	}
	switch {
	case cmd == "rev-parse --show-toplevel":
		if root == "" {
			return nil, exitCodeError{code: gitNotARepo}
		}
		return []byte(root + "\n"), nil
	case cmd == "rev-parse --abbrev-ref HEAD":
		if b, ok := f.branches[root]; ok {
			return []byte(b + "\n"), nil
		}
		return []byte("now-branch\n"), nil
	case strings.HasPrefix(cmd, "rev-list --count "):
		ref, _, _ := strings.Cut(strings.TrimPrefix(cmd, "rev-list --count "), "..")
		if n, ok := f.counts[ref]; ok {
			return []byte(strconv.Itoa(n) + "\n"), nil
		}
		return nil, exitCodeError{code: 128}
	case cmd == `config -z --show-scope --get-regexp ^(filter|lfs\.extension)\.`:
		// No filter drivers.
		return nil, exitCodeError{code: 1}
	case cmd == "status --porcelain -z --ignore-submodules=dirty --no-renames":
		entries, ok := f.status[dir]
		if !ok {
			return nil, exitCodeError{code: 128}
		}
		return []byte(strings.Join(entries, "\x00") + "\x00"), nil
	case strings.HasPrefix(cmd, "merge-base --is-ancestor "):
		if slices.Contains(f.contains, strings.TrimPrefix(cmd, "merge-base --is-ancestor ")) {
			return nil, nil
		}
		return nil, exitCodeError{code: 1}
	}
	return nil, errors.New("unexpected git call: " + cmd)
}

// called returns the recorded calls whose arguments start with prefix.
func (f *fakeGit) called(prefix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if _, args, _ := strings.Cut(c, ": "); strings.HasPrefix(args, prefix) {
			out = append(out, c)
		}
	}
	return out
}

// fakeBranchPRs answers `gh pr list --head=<branch>` with pr(dir, branch)
// and records each call as "dir branch".
type fakeBranchPRs struct {
	mu    sync.Mutex
	calls []string
	pr    func(dir, branch string) *branchPR
}

func (f *fakeBranchPRs) run(_ context.Context, dir string, args ...string) ([]byte, error) {
	branch := ""
	for _, a := range args {
		if b, ok := strings.CutPrefix(a, "--head="); ok {
			branch = b
		}
	}
	f.mu.Lock()
	f.calls = append(f.calls, dir+" "+branch)
	f.mu.Unlock()
	if branch == "" {
		return nil, errors.New("unexpected gh call: " + strings.Join(args, " "))
	}
	var found []map[string]string
	if f.pr != nil {
		if pr := f.pr(dir, branch); pr != nil {
			found = append(found, map[string]string{"url": pr.url, "state": pr.state, "headRefOid": pr.headOID})
		}
	}
	return json.Marshal(found)
}

func (f *fakeBranchPRs) callList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.calls...)
}

// tempBase returns a temporary directory with its symlinks resolved, as
// git reports roots.
func tempBase(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	return base
}

// mkdirs creates directories under base and returns their paths.
func mkdirs(t *testing.T, base string, rels ...string) []string {
	t.Helper()
	out := make([]string, len(rels))
	for i, rel := range rels {
		out[i] = filepath.Join(base, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(out[i], 0o755))
	}
	return out
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func appendFile(t *testing.T, path string, content []byte) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	_, err = f.Write(content)
	require.NoError(t, err)
	require.NoError(t, f.Close())
}
