package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"go.kenn.io/agentsview/internal/live"
	"go.kenn.io/agentsview/internal/live/gitsafe"
)

var (
	// ErrMainCheckout reports a session that runs in a repository's main
	// checkout: only linked worktrees are removed.
	ErrMainCheckout = errors.New("the session runs in the main checkout, not a worktree")
	// ErrNotWorktree reports a folder that is no linked worktree of a
	// repository this package can find.
	ErrNotWorktree = errors.New("the session's folder is not a git worktree")
	// ErrWorktreeInUse reports a worktree another running session uses.
	ErrWorktreeInUse = errors.New("another running session uses this worktree")
	// ErrNotAppWorktree reports a worktree the app did not make: it is
	// the user's to remove.
	ErrNotAppWorktree = errors.New("the app did not make this worktree; remove it yourself")
	// ErrUnsafeFilter reports a repo whose config names a filter driver
	// that cannot be turned off for the check for work to lose.
	ErrUnsafeFilter = errors.New("this repo's git config names a filter that cannot be turned off; remove the worktree yourself")
	// ErrRecentlyStarted reports a worktree a session started in less
	// than a minute ago, which the live scan may not show yet.
	ErrRecentlyStarted = errors.New("a session started in this worktree less than a minute ago")
	// ErrRecordsUnreadable reports a record of the app's worktrees that
	// cannot be read; nothing is removed then.
	ErrRecordsUnreadable = errors.New("the record of the app's worktrees cannot be read")
	// ErrPathChanged reports a worktree other than the one the user
	// confirmed; *PathChangedError carries the current one.
	ErrPathChanged = errors.New("the session's worktree is not the one confirmed")
	// ErrWouldLoseWork reports a worktree with uncommitted changes or
	// commits no remote or other branch has; *LostWorkError counts them.
	ErrWouldLoseWork = errors.New("cleaning up would lose uncommitted changes or unpushed commits")
)

// PathChangedError is ErrPathChanged with the worktree Cleanup would
// remove.
type PathChangedError struct{ Path string }

func (e *PathChangedError) Error() string        { return ErrPathChanged.Error() }
func (e *PathChangedError) Is(target error) bool { return target == ErrPathChanged }

// LostWork counts what removing a worktree (and deleting its branch) would
// lose.
type LostWork struct {
	// Uncommitted counts changed and untracked files.
	Uncommitted int `json:"uncommitted"`
	// UnpushedCommits counts commits on no remote and no branch that
	// stays.
	UnpushedCommits int `json:"unpushed_commits"`
}

// LostWorkError is ErrWouldLoseWork with the counts.
type LostWorkError struct{ LostWork }

func (e *LostWorkError) Error() string        { return ErrWouldLoseWork.Error() }
func (e *LostWorkError) Is(target error) bool { return target == ErrWouldLoseWork }

// CleanupRequest is what the user confirmed.
type CleanupRequest struct {
	// ExpectedPath is the worktree the user agreed to remove; Cleanup
	// refuses with ErrPathChanged when the session's worktree is another
	// one. Empty skips the check.
	ExpectedPath string
	// Force removes the worktree and deletes the branch even when that
	// loses uncommitted changes or unpushed commits.
	Force bool
}

// CleanupResult tells what Cleanup removed.
type CleanupResult struct {
	// Terminal is what happened to the session's tab: none when the
	// session had already ended.
	Terminal string `json:"terminal" enum:"none,closed,left_open"`
	// Branch is the worktree's branch; empty when it was detached.
	Branch string `json:"branch,omitempty"`
	// BranchDeleted reports that the local branch was deleted. Only a
	// branch the app created along with the worktree is deleted, and only
	// while the worktree still has it checked out.
	BranchDeleted bool `json:"branch_deleted"`
}

// Cleanup removes a worktree the app made for a session, and the branch
// when the app made that too. It refuses a main checkout, a worktree the
// app did not make, one other than
// req.ExpectedPath, one a running session uses or started in within the
// last minute and, unless req.Force, one whose removal would lose
// uncommitted changes or unpushed commits; all checks run before anything
// ends or is removed. A running session is closed first, and the checks
// for other sessions and lost work run again, on a fresh scan, right
// before the removal. Create and Cleanup take turns per worktree.
func (s *Service) Cleanup(ctx context.Context, id string, req CleanupRequest) (CleanupResult, error) {
	sess, err := s.lookup(ctx, id)
	if err != nil {
		return CleanupResult{}, err
	}
	if !plainPath(sess.Cwd) {
		return CleanupResult{}, ErrFolderNotPlain
	}
	top, err := s.worktreeTop(ctx, sess.Cwd)
	if err != nil {
		return CleanupResult{}, err
	}
	return s.cleanup(ctx, &sess, top, req)
}

// AppWorktree is a worktree the app made.
type AppWorktree struct {
	// Path is the worktree's folder.
	Path string `json:"path"`
	// Branch is the branch the app checked out in it.
	Branch string `json:"branch"`
}

// EndedWorktree returns the worktree the app made that folder (an ended
// session's working directory) is in, if one is and its folder still
// exists. It reads the app's records only: no git runs in folder.
func (s *Service) EndedWorktree(folder string) (AppWorktree, bool, error) {
	if !plainPath(folder) {
		return AppWorktree{}, false, nil
	}
	top, rec, ok, err := s.records.find(canonical(folder))
	if err != nil || !ok || !pathExists(top) {
		return AppWorktree{}, false, err
	}
	return AppWorktree{Path: top, Branch: rec.Branch}, true, nil
}

// CleanupEnded removes the worktree the app made that folder (an ended
// session's working directory) is in, as Cleanup does for a running
// session: with the same checks, and refusing with ErrWorktreeInUse while
// any running session works there. ErrNotAppWorktree when folder is in
// none.
func (s *Service) CleanupEnded(ctx context.Context, folder string, req CleanupRequest) (CleanupResult, error) {
	if !plainPath(folder) {
		return CleanupResult{}, ErrFolderNotPlain
	}
	top, _, ok, err := s.records.find(canonical(folder))
	if err != nil {
		return CleanupResult{}, err
	}
	if !ok {
		return CleanupResult{}, ErrNotAppWorktree
	}
	return s.cleanup(ctx, nil, top, req)
}

// cleanup removes worktree top; sess is the running session that works
// there, closed first, or nil for one that ended.
func (s *Service) cleanup(ctx context.Context, sess *live.Session, top string, req CleanupRequest) (CleanupResult, error) {
	if req.ExpectedPath != "" && (!plainPath(req.ExpectedPath) || !samePath(req.ExpectedPath, top)) {
		return CleanupResult{}, &PathChangedError{Path: top}
	}
	done, err := s.records.take(ctx, top)
	if err != nil {
		return CleanupResult{}, err
	}
	defer done()
	// The record before the other git calls: past worktreeTop (which a
	// running session's folder needs to find its worktree), git runs only
	// in worktrees the app made.
	rec, ok, err := s.records.get(top)
	if err != nil {
		return CleanupResult{}, err
	}
	if !ok {
		if info, err := os.Lstat(filepath.Join(top, ".git")); err == nil && info.IsDir() {
			return CleanupResult{}, ErrMainCheckout
		}
		return CleanupResult{}, ErrNotAppWorktree
	}
	main, entry, err := s.findMainRepo(ctx, top)
	if err != nil {
		return CleanupResult{}, err
	}
	if s.records.startedRecently(top) {
		return CleanupResult{}, ErrRecentlyStarted
	}
	snap, err := s.sessions.Snapshot(ctx)
	if err != nil {
		return CleanupResult{}, fmt.Errorf("lifecycle: live sessions: %w", err)
	}
	// An ended session has no process: every running session is another.
	pid := 0
	if sess != nil {
		pid = sess.PID
	}
	if usedByOther(snap.Sessions, pid, top) {
		return CleanupResult{}, ErrWorktreeInUse
	}
	branch := strings.TrimPrefix(entry.branch, "refs/heads/")
	deleteBranch := rec.BranchCreated && branch != "" && branch == rec.Branch
	// Even when the user accepts losing work: what is lost in a submodule
	// is not counted.
	if err := s.checkNoSubmodules(ctx, top); err != nil {
		return CleanupResult{}, err
	}
	if !req.Force {
		if err := s.checkNoLostWork(ctx, main, top, branch, deleteBranch); err != nil {
			return CleanupResult{}, err
		}
	}

	result := CleanupResult{Terminal: TerminalNone, Branch: branch}
	if sess != nil && sess.Status != live.StatusFinished {
		closed, err := s.closeSession(ctx, *sess)
		switch {
		case errors.Is(err, ErrEnded):
			// It ended meanwhile.
		case err != nil:
			return CleanupResult{}, err
		default:
			result.Terminal = closed.Terminal
		}
	}

	// The snapshot may be seconds old, and closing took seconds more: a
	// session that started in the worktree meanwhile shows only in a
	// fresh scan.
	fresh, err := s.fresh.Snapshot(ctx)
	if err != nil {
		return result, fmt.Errorf("lifecycle: live sessions: %w", err)
	}
	if usedByOther(fresh.Sessions, pid, top) {
		return result, ErrWorktreeInUse
	}
	// The session may have written more before it ended.
	if err := s.checkNoSubmodules(ctx, top); err != nil {
		return result, err
	}
	if !req.Force {
		if err := s.checkNoLostWork(ctx, main, top, branch, deleteBranch); err != nil {
			return result, err
		}
	}

	if pathExists(top) {
		if _, err := s.git(ctx, worktreeTimeout, main, "worktree", "remove", "--force", "--", top); err != nil {
			return result, err
		}
	}
	// Drops the records of worktrees whose folder is gone, this one
	// included when it was deleted by hand.
	if _, err := s.git(ctx, commandTimeout, main, "worktree", "prune"); err != nil {
		return result, err
	}
	if deleteBranch {
		_, err := s.git(ctx, commandTimeout, main, "branch", "-D", "--", branch)
		result.BranchDeleted = err == nil
	}
	if err := s.records.put(top, nil); err != nil {
		return result, err
	}
	return result, nil
}

// checkNoSubmodules refuses with ErrSubmodules a worktree that holds an
// initialized submodule. `git worktree remove --force` deletes a
// submodule's files and its repository with it, and the check for work to
// lose does not look inside submodules (gitsafe.StatusArgs): their own
// changes and commits would go unseen.
func (s *Service) checkNoSubmodules(ctx context.Context, top string) error {
	if !pathExists(top) {
		return nil
	}
	// The index lists a submodule as a gitlink (mode 160000); reading it
	// runs nothing.
	out, err := s.git(ctx, commandTimeout, top, "ls-files", "-s", "-z")
	if err != nil {
		return err
	}
	for entry := range strings.SplitSeq(string(out), "\x00") {
		meta, path, ok := strings.Cut(entry, "\t")
		if ok && strings.HasPrefix(meta, "160000 ") && pathExists(filepath.Join(top, filepath.FromSlash(path), ".git")) {
			return ErrSubmodules
		}
	}
	return nil
}

// checkNoLostWork refuses with a *LostWorkError when removing top, and
// deleting branch when deleteBranch, would lose files or commits.
func (s *Service) checkNoLostWork(ctx context.Context, main, top, branch string, deleteBranch bool) error {
	lost, err := s.lostWork(ctx, main, top, branch, deleteBranch)
	if err != nil {
		return err
	}
	if lost.Uncommitted > 0 || lost.UnpushedCommits > 0 {
		return &LostWorkError{LostWork: lost}
	}
	return nil
}

// lostWork counts the changed and untracked files in top and the commits
// of its HEAD that no remote-tracking branch and no local branch that
// stays has. A worktree folder deleted by hand has no files left; its
// branch's commits count when the branch is to be deleted.
func (s *Service) lostWork(ctx context.Context, main, top, branch string, deleteBranch bool) (LostWork, error) {
	var lost LostWork
	dir, rev := top, "HEAD"
	if pathExists(top) {
		off, err := s.filtersOff(ctx, top)
		if err != nil {
			return LostWork{}, err
		}
		out, err := s.git(ctx, commandTimeout, top, append(append(off, "status", "--porcelain"), gitsafe.StatusArgs...)...)
		if err != nil {
			return LostWork{}, err
		}
		for line := range strings.SplitSeq(string(out), "\n") {
			if strings.TrimSpace(line) != "" {
				lost.Uncommitted++
			}
		}
	} else if deleteBranch {
		dir, rev = main, "refs/heads/"+branch
	} else {
		return lost, nil
	}
	args := []string{"rev-list", "--count", rev, "--not", "--remotes"}
	if deleteBranch {
		// The branch to be deleted keeps nothing. Branch names come from
		// Create, which allows no glob characters.
		args = append(args, "--exclude="+branch)
	}
	args = append(args, "--branches")
	out, err := s.git(ctx, commandTimeout, dir, args...)
	if err != nil {
		return LostWork{}, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return LostWork{}, fmt.Errorf("lifecycle: git rev-list: %w", err)
	}
	lost.UnpushedCommits = n
	return lost, nil
}

// filtersOff returns the `-c` options that turn off the filter drivers
// the repo at top configures (see gitsafe.FiltersOff).
func (s *Service) filtersOff(ctx context.Context, top string) ([]string, error) {
	off, ok, err := gitsafe.ReadFiltersOff(ctx, func(ctx context.Context, args ...string) ([]byte, error) {
		return s.git(ctx, commandTimeout, top, args...)
	})
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrUnsafeFilter
	}
	return off, nil
}

// worktreeTop returns the top folder of the checkout dir is in. A folder
// that is gone (deleted by hand) is taken to be the top itself.
func (s *Service) worktreeTop(ctx context.Context, dir string) (string, error) {
	if !pathExists(dir) {
		return canonical(dir), nil
	}
	out, err := s.git(ctx, commandTimeout, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", ErrNotWorktree
	}
	return canonical(strings.TrimSpace(string(out))), nil
}

// findMainRepo finds the main checkout of the linked worktree top and the
// worktree's entry in it. The main checkout comes from the worktree's .git
// file (gitdir: <main>/.git/worktrees/<name>) or, when the folder is gone,
// from the naming rule <parent>/<repo>-<branch>: each <parent>/<prefix>
// before a '-' that is a repository listing top as its worktree.
func (s *Service) findMainRepo(ctx context.Context, top string) (string, worktree, error) {
	info, err := os.Lstat(filepath.Join(top, ".git"))
	if err == nil && info.IsDir() {
		return "", worktree{}, ErrMainCheckout
	}
	var candidates []string
	if main, ok := mainFromGitFile(top); ok {
		candidates = append(candidates, main)
	} else if err == nil {
		// A .git file this package cannot read.
		return "", worktree{}, ErrNotWorktree
	} else {
		name := filepath.Base(top)
		for i := len(name) - 1; i > 0; i-- {
			if name[i] == '-' {
				candidates = append(candidates, filepath.Join(filepath.Dir(top), name[:i]))
			}
		}
	}
	for _, main := range candidates {
		main = canonical(main)
		if !isRepo(main) {
			continue
		}
		list, err := s.worktrees(ctx, main)
		if err != nil {
			continue
		}
		for i, wt := range list {
			if !samePath(wt.path, top) {
				continue
			}
			if i == 0 {
				return "", worktree{}, ErrMainCheckout
			}
			return main, wt, nil
		}
	}
	return "", worktree{}, ErrNotWorktree
}

// mainFromGitFile reads a linked worktree's .git file, "gitdir:
// <main>/.git/worktrees/<name>", and returns <main>.
func mainFromGitFile(top string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(top, ".git"))
	if err != nil || len(data) > 4096 {
		return "", false
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
	if !ok {
		return "", false
	}
	gitdir = strings.TrimSpace(gitdir)
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(top, gitdir)
	}
	worktrees := filepath.Dir(filepath.Clean(gitdir))
	common := filepath.Dir(worktrees)
	if filepath.Base(worktrees) != "worktrees" || filepath.Base(common) != ".git" {
		return "", false
	}
	return filepath.Dir(common), true
}

// pathExists reports whether anything, even a broken link, is at path.
func pathExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// usedByOther reports whether a running session other than process pid
// works in top: its folder is in top, or its work (as the live snapshot
// read it) has a repository or changes there. Sessions are told apart by
// process, not ID: two processes may resume one session.
func usedByOther(sessions []live.Session, pid int, top string) bool {
	for _, other := range sessions {
		if other.PID == pid || other.Status == live.StatusFinished {
			continue
		}
		for _, dir := range sessionFolders(other) {
			if dir != "" && within(canonical(dir), top, true) {
				return true
			}
		}
	}
	return false
}

// sessionFolders lists the folders a session works in: its working
// directory and the repositories of its work.
func sessionFolders(sess live.Session) []string {
	folders := []string{sess.Cwd}
	if w := sess.Work; w != nil {
		folders = append(folders, w.Root)
		for _, r := range w.Repos {
			folders = append(folders, r.Path)
		}
		for _, c := range w.Changes {
			folders = append(folders, c.Path)
		}
		for _, u := range w.Unpushed {
			folders = append(folders, u.Path)
		}
	}
	return folders
}
