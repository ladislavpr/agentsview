package lifecycle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"go.kenn.io/agentsview/internal/live"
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
)

// CleanupResult tells what Cleanup removed.
type CleanupResult struct {
	// Terminal is what happened to the session's tab: none when the
	// session had already ended.
	Terminal string `json:"terminal" enum:"none,closed,left_open"`
	// Branch is the worktree's branch; empty when it was detached.
	Branch string `json:"branch,omitempty"`
	// BranchDeleted reports that the local branch was deleted. A branch
	// is deleted only when the worktree's folder carries the name the app
	// gives it (<repo>-<branch>), so a worktree made by hand keeps its
	// branch.
	BranchDeleted bool `json:"branch_deleted"`
}

// Cleanup removes the worktree a session runs in and its local branch.
// It refuses a main checkout, a folder outside the configured roots and a
// worktree another running session uses; all checks run before anything
// ends or is removed. A running session is closed first. The worktree is
// removed with --force: uncommitted changes in it are lost.
func (s *Service) Cleanup(ctx context.Context, id string) (CleanupResult, error) {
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
	if !s.roots.holdsWorktree(top) {
		return CleanupResult{}, ErrOutsideRoots
	}
	main, entry, err := s.findMainRepo(ctx, top)
	if err != nil {
		return CleanupResult{}, err
	}
	if err := s.checkNoOtherSession(ctx, sess.ID, top); err != nil {
		return CleanupResult{}, err
	}

	result := CleanupResult{Terminal: TerminalNone, Branch: strings.TrimPrefix(entry.branch, "refs/heads/")}
	if sess.Status != live.StatusFinished {
		closed, err := s.closeSession(ctx, sess)
		switch {
		case errors.Is(err, ErrEnded):
			// It ended meanwhile.
		case err != nil:
			return CleanupResult{}, err
		default:
			result.Terminal = closed.Terminal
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
	if result.Branch != "" && worktreeDirName(main, result.Branch) == filepath.Base(top) {
		_, err := s.git(ctx, commandTimeout, main, "branch", "-D", "--", result.Branch)
		result.BranchDeleted = err == nil
	}
	return result, nil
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
		if !isRepo(main) || !s.roots.inRepoRoot(main) {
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

// checkNoOtherSession refuses a worktree another running session works
// in.
func (s *Service) checkNoOtherSession(ctx context.Context, id, top string) error {
	snap, err := s.sessions.Snapshot(ctx)
	if err != nil {
		return err
	}
	for _, other := range snap.Sessions {
		if other.ID == id || other.Status == live.StatusFinished || other.Cwd == "" {
			continue
		}
		if within(canonical(other.Cwd), top, true) {
			return ErrWorktreeInUse
		}
	}
	return nil
}

// holdsWorktree reports whether path (canonical) is strictly inside a
// configured root or the worktree folder: a worktree may be removed only
// there, and never a root itself.
func (r *Roots) holdsWorktree(path string) bool {
	for _, root := range r.roots {
		if within(path, canonical(root), false) {
			return true
		}
	}
	return r.base != "" && within(path, canonical(r.base), false)
}
