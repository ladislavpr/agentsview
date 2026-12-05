package lifecycle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	// ErrInvalidBranch reports a branch name this package does not pass
	// to git.
	ErrInvalidBranch = errors.New("invalid branch name: use letters, digits, '.', '_', '-' and '/' as git allows")
	// ErrPathTaken reports a worktree folder that already exists but is
	// not this repository's worktree of the branch.
	ErrPathTaken = errors.New("the worktree folder already exists and is not this branch's worktree")
	// ErrBranchExists reports a base branch given for a branch that
	// exists already: the branch would not start from it.
	ErrBranchExists = errors.New("the branch exists already; leave the base branch empty to work on it")
	// ErrFolderNotPlain reports a folder whose path holds control or
	// invisible formatting characters.
	ErrFolderNotPlain = errors.New("the folder is not a plain absolute path")
)

// maxBranchLen bounds branch names; git allows longer, nobody types them.
const maxBranchLen = 200

// ValidBranchName reports whether name may be passed to git as a branch:
// letters, digits, '.', '_', '-' and '/' only, and within those the rules
// of git check-ref-format (no "..", no "//", no component that starts
// with '.' or ends with ".lock", no leading '-' or '/', no trailing '/' or
// '.'). The allowlist keeps out everything a shell or git would read
// specially.
func ValidBranchName(name string) bool {
	if name == "" || len(name) > maxBranchLen || name == "HEAD" {
		return false
	}
	for i := range len(name) {
		if c := name[i]; !isAlnum(c) && c != '.' && c != '_' && c != '-' && c != '/' {
			return false
		}
	}
	if name[0] == '-' || strings.Contains(name, "..") || strings.HasSuffix(name, ".") {
		return false
	}
	for component := range strings.SplitSeq(name, "/") {
		// An empty component is a leading, trailing or doubled slash.
		if component == "" || component[0] == '.' || strings.HasSuffix(component, ".lock") {
			return false
		}
	}
	return true
}

func isAlnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// worktreeDirName is the folder name of a branch's worktree:
// <repo>-<branch>, with each '/' of the branch as '-' so the worktree is
// one folder, not a nested one.
func worktreeDirName(repo, branch string) string {
	return filepath.Base(repo) + "-" + strings.ReplaceAll(branch, "/", "-")
}

// worktreePath is where a branch's worktree of repo goes: next to the
// repository, or in the worktree folder when one is configured.
func (s *Service) worktreePath(repo, branch string) string {
	parent := filepath.Dir(repo)
	if s.worktreeBase != "" {
		parent = s.worktreeBase
	}
	return filepath.Join(parent, worktreeDirName(repo, branch))
}

// isWorktreeOf reports whether path is where worktreePath puts a branch's
// worktree of repo.
func (s *Service) isWorktreeOf(path, repo string) bool {
	return samePath(filepath.Dir(path), filepath.Dir(s.worktreePath(repo, "x"))) &&
		strings.HasPrefix(filepath.Base(path), filepath.Base(repo)+"-")
}

// worktree is one entry of `git worktree list --porcelain`.
type worktree struct {
	path   string
	branch string // refs/heads/<name>; empty when detached
}

// parseWorktrees parses `git worktree list --porcelain`: blocks of
// "worktree <path>", "HEAD <sha>", "branch <ref>" or "detached" lines,
// separated by blank lines. The main worktree comes first.
func parseWorktrees(out string) []worktree {
	var list []worktree
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case strings.HasPrefix(line, "worktree "):
			list = append(list, worktree{path: strings.TrimPrefix(line, "worktree ")})
		case strings.HasPrefix(line, "branch ") && len(list) > 0:
			list[len(list)-1].branch = strings.TrimPrefix(line, "branch ")
		}
	}
	return list
}

func (s *Service) worktrees(ctx context.Context, repo string) ([]worktree, error) {
	out, err := s.git(ctx, commandTimeout, repo, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	return parseWorktrees(string(out)), nil
}

// ensureWorktree returns the worktree of branch for repo. An existing
// folder is reused only when it is this repository's worktree of the
// branch. Otherwise the worktree is created: on a new branch (from base,
// or HEAD when base is empty), or on the branch when it exists and no base
// was given; a base for a branch that exists is refused, since it would be
// ignored. A created worktree is recorded first, so that Cleanup may
// remove it later, and with it a branch made here. created reports a new
// worktree.
func (s *Service) ensureWorktree(ctx context.Context, repo, branch, base string) (path string, created bool, err error) {
	path = s.worktreePath(repo, branch)
	if _, statErr := os.Lstat(path); statErr == nil {
		list, err := s.worktrees(ctx, repo)
		if err != nil {
			return "", false, err
		}
		for _, wt := range list {
			if samePath(wt.path, path) && wt.branch == "refs/heads/"+branch {
				return path, false, nil
			}
		}
		return "", false, ErrPathTaken
	}
	_, showErr := s.git(ctx, commandTimeout, repo, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	exists := showErr == nil
	if exists && base != "" {
		return "", false, ErrBranchExists
	}
	key := canonical(path)
	if err := s.records.put(key, &worktreeRecord{Branch: branch, BranchCreated: !exists}); err != nil {
		return "", false, err
	}
	// "--" ends the options, so no path is read as one.
	args := []string{"worktree", "add", "--", path, branch}
	if !exists {
		args = []string{"worktree", "add", "-b", branch, "--", path}
		if base != "" {
			args = append(args, base)
		}
	}
	if _, err := s.git(ctx, worktreeTimeout, repo, args...); err != nil {
		// Nothing was made. A record left behind by a failed write names
		// a folder that does not exist; it matters to no Cleanup.
		_ = s.records.put(key, nil)
		return "", false, err
	}
	return path, true, nil
}

// resolveFolder checks that path ("~" expanded) is a folder and returns
// it with symbolic links resolved.
func (s *Service) resolveFolder(path string) (string, error) {
	path = ExpandHome(path, s.home)
	if !plainPath(path) {
		return "", ErrFolderNotPlain
	}
	folder := canonical(path)
	if info, err := os.Stat(folder); err != nil || !info.IsDir() {
		return "", ErrNotFolder
	}
	return folder, nil
}

// repoTop returns the top folder of the git checkout folder is in, with
// symbolic links resolved.
func (s *Service) repoTop(ctx context.Context, folder string) (string, error) {
	out, err := s.git(ctx, commandTimeout, folder, "rev-parse", "--show-toplevel")
	top := strings.TrimSpace(string(out))
	if err != nil || top == "" {
		return "", ErrNotRepo
	}
	return canonical(top), nil
}

// PlainPath reports whether dir is a folder Create would start in: see
// plainPath.
func PlainPath(dir string) bool { return plainPath(dir) }

// plainPath reports whether dir is an absolute path of valid UTF-8 without
// control, format, or line and paragraph separator characters: it goes
// into a terminal and the UI, where those could act or hide text.
func plainPath(dir string) bool {
	if !filepath.IsAbs(dir) || !utf8.ValidString(dir) {
		return false
	}
	for _, r := range dir {
		if unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) {
			return false
		}
	}
	return true
}
