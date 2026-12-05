package work

import (
	"context"
	"encoding/json/v2"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Runner runs a command (git or gh) in dir and returns its standard
// output. On failure it returns whatever the command printed along with the
// error; an error with an ExitCode() int method tells the exit status, as
// *exec.ExitError does.
type Runner func(ctx context.Context, dir string, args ...string) ([]byte, error)

const (
	// gitTimeout bounds each git call.
	gitTimeout = 3 * time.Second
	// branchPRTimeout bounds `gh pr list`.
	branchPRTimeout = 5 * time.Second
	// shortTTL is how long a branch, a commit count and a `git status` stay
	// cached: sessions are polled every few seconds, and these rarely change
	// faster.
	shortTTL = 5 * time.Second
	// rootTTL is how long a directory's repo root and a repo's main
	// checkout stay cached: they rarely change, but a folder can become a
	// repo (git init) or a worktree be moved, and the caches must not grow
	// with every folder sessions ever touched.
	rootTTL = 5 * time.Minute
	// branchPRTTL and noBranchPRTTL are how long a branch's pull request,
	// or the lack of one, stays cached.
	branchPRTTL   = 60 * time.Second
	noBranchPRTTL = 30 * time.Second
	// gitNotARepo is git's exit status outside a repository.
	gitNotARepo = 128
)

// binaryCandidates are checked before PATH: an app started from the Dock or
// a launch agent does not see the Homebrew directories on PATH.
var binaryCandidates = []string{"/opt/homebrew/bin", "/usr/local/bin"}

// findBinary returns the path of a command-line tool, or "" when it is
// not installed.
func findBinary(name string) string {
	for _, dir := range binaryCandidates {
		path := filepath.Join(dir, name)
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path
		}
	}
	if path, err := exec.LookPath(name); err == nil {
		return path
	}
	return ""
}

// execRunner runs bin with extra environment variables; with bin empty
// (not installed) every call fails with exec.ErrNotFound.
func execRunner(bin string, env ...string) Runner {
	return func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		if bin == "" {
			return nil, exec.ErrNotFound
		}
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), env...)
		return cmd.Output()
	}
}

// gitSafetyArgs go before every git command. The folders git runs in come
// from transcripts, so their repo config is not trusted: a planted
// core.fsmonitor would run a program on `git status`, and a bare repo
// planted inside a checkout would bring its own config. Polling also
// takes no optional locks (.git/index.lock), so it never gets in the way
// of a session's own git calls.
var gitSafetyArgs = []string{"-c", "core.fsmonitor=false", "-c", "safe.bareRepository=explicit", "--no-optional-locks"}

// safeGit returns run with gitSafetyArgs before every command.
func safeGit(run Runner) Runner {
	return func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		return run(ctx, dir, append(slices.Clone(gitSafetyArgs), args...)...)
	}
}

// exitCoder is an error that carries an exit status.
type exitCoder interface {
	error
	ExitCode() int
}

// exitCode returns the exit status an error carries, or -1.
func exitCode(err error) int {
	if coded, ok := errors.AsType[exitCoder](err); ok {
		return coded.ExitCode()
	}
	return -1
}

// flight runs one call per key at a time; callers with the same key share
// it.
type flight[V any] struct {
	mu    sync.Mutex
	calls map[string]*flightCall[V]
}

type flightCall[V any] struct {
	done chan struct{}
	val  V
}

// do returns the result of fn for key, starting it unless a call for key
// runs. fn is shared by every waiter, so it starts from
// context.Background(): one waiter's cancellation must not fail the others.
// fn bounds itself with its command timeout.
func (f *flight[V]) do(ctx context.Context, key string, fn func(context.Context) V) (V, error) {
	f.mu.Lock()
	if f.calls == nil {
		f.calls = map[string]*flightCall[V]{}
	}
	c, ok := f.calls[key]
	if !ok {
		c = &flightCall[V]{done: make(chan struct{})}
		f.calls[key] = c
		go func() {
			c.val = fn(context.Background())
			f.mu.Lock()
			delete(f.calls, key)
			f.mu.Unlock()
			close(c.done)
		}()
	}
	f.mu.Unlock()
	select {
	case <-c.done:
		return c.val, nil
	case <-ctx.Done():
		var zero V
		return zero, ctx.Err()
	}
}

type cached[V any] struct {
	val V
	at  time.Time
	ttl time.Duration
}

func (c cached[V]) fresh(now time.Time) bool { return now.Sub(c.at) < c.ttl }

// branchPR is the latest pull request whose head is a branch.
type branchPR struct {
	url   string
	state string
	// headOID is the commit the PR's head points to on GitHub.
	headOID string
}

// changedFiles is a repo's uncommitted changes; ok is false when git
// failed.
type changedFiles struct {
	files []string
	ok    bool
}

// gitInfo asks git and gh about repos, caching the answers that are asked
// for on every poll.
type gitInfo struct {
	git, gh Runner
	now     func() time.Time
	// pause holds the branch lookups back; the Tracker's status reads
	// share it.
	pause *ghPause

	mu sync.Mutex
	// roots maps an existing directory to its repo root, "" when it is in
	// no repo.
	roots         map[string]cached[string]
	mainWorktrees map[string]cached[string]
	branches      map[string]cached[string]
	commits       map[string]cached[*int]
	statuses      map[string]cached[changedFiles]
	branchPRs     map[string]cached[*branchPR]

	statusFlight   flight[changedFiles]
	branchPRFlight flight[*branchPR]
}

// newGitInfo returns a gitInfo that runs every git command through
// safeGit.
func newGitInfo(git, gh Runner, now func() time.Time) *gitInfo {
	return &gitInfo{
		git:           safeGit(git),
		gh:            gh,
		now:           now,
		pause:         &ghPause{},
		roots:         map[string]cached[string]{},
		mainWorktrees: map[string]cached[string]{},
		branches:      map[string]cached[string]{},
		commits:       map[string]cached[*int]{},
		statuses:      map[string]cached[changedFiles]{},
		branchPRs:     map[string]cached[*branchPR]{},
	}
}

// output runs git in dir, trimmed; "" on any failure.
func (g *gitInfo) output(ctx context.Context, dir string, args ...string) string {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	out, err := g.git(ctx, dir, args...)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// repoRoot returns the root of the repo (or worktree) holding dir, or "".
// The directory may no longer exist (a session can delete what it created):
// its nearest existing parent is asked.
func (g *gitInfo) repoRoot(ctx context.Context, dir string) string {
	existing := dir
	for {
		if info, err := os.Stat(existing); err == nil && info.IsDir() {
			break
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return ""
		}
		existing = parent
	}
	now := g.now()
	g.mu.Lock()
	c, ok := g.roots[existing]
	g.mu.Unlock()
	if ok && c.fresh(now) {
		return c.val
	}
	callCtx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	out, err := g.git(callCtx, existing, "rev-parse", "--show-toplevel")
	root := ""
	switch {
	case err == nil:
		root = filepath.FromSlash(strings.TrimSpace(string(out)))
	case exitCode(err) == gitNotARepo:
		root = ""
	default:
		// A timeout or a missing git: ask again next time.
		return ""
	}
	g.mu.Lock()
	g.roots[existing] = cached[string]{val: root, at: now, ttl: rootTTL}
	g.mu.Unlock()
	return root
}

// branch returns the branch checked out in root ("HEAD" when detached),
// or "".
func (g *gitInfo) branch(ctx context.Context, root string) string {
	now := g.now()
	g.mu.Lock()
	c, ok := g.branches[root]
	g.mu.Unlock()
	if ok && c.fresh(now) {
		return c.val
	}
	branch := g.output(ctx, root, "rev-parse", "--abbrev-ref", "HEAD")
	g.mu.Lock()
	g.branches[root] = cached[string]{val: branch, at: now, ttl: shortTTL}
	g.mu.Unlock()
	return branch
}

// countCommitsNotIn returns how many commits of branch ref lacks
// (`git rev-list --count ref..branch`), or nil when git cannot tell (a ref
// missing here, such as a PR head pushed from another clone).
func (g *gitInfo) countCommitsNotIn(ctx context.Context, dir, branch, ref string) *int {
	out := g.output(ctx, dir, "rev-list", "--count", ref+".."+branch)
	n, err := strconv.Atoi(out)
	if err != nil {
		return nil
	}
	return &n
}

// mainWorktree returns the main checkout of the repo whose root is root,
// or "". Cached for rootTTL once known.
func (g *gitInfo) mainWorktree(ctx context.Context, root string) string {
	now := g.now()
	g.mu.Lock()
	c, ok := g.mainWorktrees[root]
	g.mu.Unlock()
	if ok && c.fresh(now) {
		return c.val
	}
	main := ""
	out := g.output(ctx, root, "worktree", "list", "--porcelain")
	// The first "worktree" line is always the main worktree.
	for l := range strings.SplitSeq(out, "\n") {
		if path, ok := strings.CutPrefix(l, "worktree "); ok {
			main = filepath.FromSlash(path)
			break
		}
	}
	if main == "" {
		return ""
	}
	g.mu.Lock()
	g.mainWorktrees[root] = cached[string]{val: main, at: now, ttl: rootTTL}
	g.mu.Unlock()
	return main
}

// readChangedFiles lists the uncommitted changes of the repo whose root is
// root (modified, staged or untracked files) as absolute paths. An
// untracked directory is one entry ending in a separator, as git lists it.
func (g *gitInfo) readChangedFiles(ctx context.Context, root string) changedFiles {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	off, ok := g.filtersOff(ctx, root)
	if !ok {
		return changedFiles{}
	}
	// -z: raw paths (no quoting), NUL-separated; status lines start with a
	// space, so no trimming. --ignore-submodules=dirty: git would read the
	// files of each submodule through the submodule's own drivers, which
	// filtersOff does not turn off. A submodule moved to another commit is
	// still listed.
	out, err := g.git(ctx, root, append(off, "status", "--porcelain", "-z", "--ignore-submodules=dirty")...)
	if err != nil {
		return changedFiles{}
	}
	files := []string{}
	entries := strings.Split(string(out), "\x00")
	for i := 0; i < len(entries); i++ {
		entry := entries[i]
		if len(entry) < 4 {
			continue
		}
		rel := entry[3:]
		path := filepath.Join(root, filepath.FromSlash(rel))
		if strings.HasSuffix(rel, "/") {
			path += string(filepath.Separator)
		}
		files = append(files, path)
		// A rename or copy (staged or not) is followed by the path it came
		// from.
		if strings.ContainsAny(entry[:2], "RC") {
			i++
		}
	}
	return changedFiles{files: files, ok: true}
}

// changedFiles returns the uncommitted changes of a repo: one `git status`
// per repo at a time, shared by the sessions working in it, and cached
// briefly.
func (g *gitInfo) changedFiles(ctx context.Context, root string) (changedFiles, error) {
	if c, ok := g.cachedStatus(root); ok {
		return c, nil
	}
	return g.statusFlight.do(ctx, root, func(ctx context.Context) changedFiles {
		// A call that finished just before this one started left its
		// answer.
		if c, ok := g.cachedStatus(root); ok {
			return c
		}
		files := g.readChangedFiles(ctx, root)
		g.mu.Lock()
		g.statuses[root] = cached[changedFiles]{val: files, at: g.now(), ttl: shortTTL}
		g.mu.Unlock()
		return files
	})
}

func (g *gitInfo) cachedStatus(root string) (changedFiles, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	c, ok := g.statuses[root]
	return c.val, ok && c.fresh(g.now())
}

// cachedBranchPR returns the pull request last found for key (nil when
// none or never looked up) and whether that answer is fresh.
func (g *gitInfo) cachedBranchPR(key string) (*branchPR, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	c, ok := g.branchPRs[key]
	return c.val, ok && c.fresh(g.now())
}

// branchPR returns the latest pull request whose head is branch, or nil.
// Overlapping polls, and sessions in the same repo, share one `gh` call per
// branch. While GitHub reads are paused (the hourly budget runs low, or gh
// is missing or logged out) it runs no gh and returns what it found last.
func (g *gitInfo) branchPR(ctx context.Context, dir, branch string) (*branchPR, error) {
	key := dir + "\x00" + branch
	if pr, ok := g.cachedBranchPR(key); ok || g.pause.active(g.now()) {
		return pr, nil
	}
	return g.branchPRFlight.do(ctx, key, func(ctx context.Context) *branchPR {
		if pr, ok := g.cachedBranchPR(key); ok || g.pause.active(g.now()) {
			return pr
		}
		pr, available := g.lookUpBranchPR(ctx, dir, branch)
		if !available {
			g.pause.extend(g.now().Add(ghBackoff))
			last, _ := g.cachedBranchPR(key)
			return last
		}
		ttl := noBranchPRTTL
		if pr != nil {
			ttl = branchPRTTL
		}
		g.mu.Lock()
		g.branchPRs[key] = cached[*branchPR]{val: pr, at: g.now(), ttl: ttl}
		g.mu.Unlock()
		return pr
	})
}

// branchPRCandidates is how many of a branch name's latest pull requests
// are looked at for one of this repo's own.
const branchPRCandidates = 5

// lookUpBranchPR asks gh for the latest pull request whose head is
// branch; available is false when gh is missing or logged out.
func (g *gitInfo) lookUpBranchPR(ctx context.Context, dir, branch string) (pr *branchPR, available bool) {
	ghCtx, cancel := context.WithTimeout(ctx, branchPRTimeout)
	defer cancel()
	// `gh pr list --head` rather than `gh pr view`, which reads a numeric
	// branch name as a PR number; `--state all` so merged and closed PRs
	// still show their status. --head= keeps a branch name starting with
	// "-" a value.
	out, err := g.gh(ghCtx, dir, "pr", "list", "--head="+branch,
		"--json", "url,state,headRefOid,isCrossRepository", "--state", "all",
		"--limit", strconv.Itoa(branchPRCandidates))
	if err != nil {
		return nil, !ghUnavailable(err)
	}
	var found []struct {
		URL        string `json:"url"`
		State      string `json:"state"`
		HeadRefOID string `json:"headRefOid"`
		CrossRepo  bool   `json:"isCrossRepository"`
	}
	if json.Unmarshal(out, &found) != nil {
		return nil, true
	}
	// --head matches the branch name in any fork: a fork's pull request
	// with the same branch name is someone else's, unless its head is in
	// the local branch (the session pushed it to its own fork).
	for _, pr := range found {
		if pr.URL == "" || (pr.CrossRepo && !g.containsCommit(ctx, dir, branch, pr.HeadRefOID)) {
			continue
		}
		return &branchPR{url: pr.URL, state: pr.State, headOID: pr.HeadRefOID}, true
	}
	return nil, true
}

// containsCommit reports whether branch in dir contains the commit oid.
func (g *gitInfo) containsCommit(ctx context.Context, dir, branch, oid string) bool {
	if !commitOID.MatchString(oid) {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	_, err := g.git(ctx, dir, "merge-base", "--is-ancestor", oid, branch)
	return err == nil
}

// dropExpired forgets cached answers past their time, so the caches stay
// bounded by the repos sessions currently work in.
func (g *gitInfo) dropExpired() {
	now := g.now()
	g.mu.Lock()
	defer g.mu.Unlock()
	dropStale(g.roots, now)
	dropStale(g.mainWorktrees, now)
	dropStale(g.branches, now)
	dropStale(g.commits, now)
	dropStale(g.statuses, now)
	if !g.pause.active(now) {
		dropStale(g.branchPRs, now)
	} else {
		// While gh is paused the last answers stand in, as stale statuses
		// do, for up to maxStale.
		for k, c := range g.branchPRs {
			if now.Sub(c.at) >= maxStale {
				delete(g.branchPRs, k)
			}
		}
	}
}

func dropStale[V any](m map[string]cached[V], now time.Time) {
	for k, c := range m {
		if !c.fresh(now) {
			delete(m, k)
		}
	}
}

// filtersOff returns `-c` options that turn off every filter driver the
// repo at root configures in its own config. `git status` runs a driver's
// clean command on files whose index entry is stale, and the repo's config
// is not trusted (see gitSafetyArgs); reading the config runs nothing.
// Drivers from the user's global or system config, such as Git LFS, stay
// on: without them every stale large file would read as changed. ok is
// false when the config cannot be read, or names a driver the options
// cannot express.
func (g *gitInfo) filtersOff(ctx context.Context, root string) (args []string, ok bool) {
	out, err := g.git(ctx, root, "config", "-z", "--show-scope", "--get-regexp", `^filter\.`)
	if err != nil {
		// Exit status 1: no filter.* keys.
		return nil, exitCode(err) == 1
	}
	seen := map[string]bool{}
	// Each key is two NUL-terminated fields: its scope, then the key and
	// its value separated by a newline.
	fields := strings.Split(string(out), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		if scope := fields[i]; scope == "global" || scope == "system" {
			continue
		}
		key, _, _ := strings.Cut(fields[i+1], "\n")
		name, ok := strings.CutPrefix(key, "filter.")
		if !ok {
			continue
		}
		dot := strings.LastIndexByte(name, '.')
		if dot < 0 {
			// filter.<var> with no driver name configures nothing.
			continue
		}
		// An empty name (filter..clean) is a driver too: a file whose
		// attribute is `filter=` runs it.
		name = name[:dot]
		if seen[name] {
			continue
		}
		// `-c` splits at the first "=", so a name holding one cannot be
		// set; such a repo goes without a status.
		if strings.Contains(name, "=") {
			return nil, false
		}
		seen[name] = true
		args = append(args,
			"-c", "filter."+name+".clean=",
			"-c", "filter."+name+".process=",
			"-c", "filter."+name+".required=false")
	}
	return args, true
}
