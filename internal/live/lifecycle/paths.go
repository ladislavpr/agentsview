package lifecycle

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

var (
	// ErrNotFolder reports a folder to start in that does not exist or is
	// not a folder.
	ErrNotFolder = errors.New("the folder does not exist")
	// ErrNotRepo reports a folder outside any git repository, where a
	// branch was asked for.
	ErrNotRepo = errors.New("the folder is not in a git repository")
)

// ExpandHome replaces a leading "~" or "~/" with home. "~user" is left as
// it is.
func ExpandHome(path, home string) string {
	switch {
	case path == "~":
		return home
	case strings.HasPrefix(path, "~/"):
		return filepath.Join(home, path[2:])
	default:
		return path
	}
}

// isRepo reports whether dir is the top of a git checkout: it has a .git
// folder, or a .git file as a linked worktree has.
func isRepo(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}

// within reports whether path is inside dir, or is dir when orEqual.
// Both are canonical.
func within(path, dir string, orEqual bool) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	if rel == "." {
		return orEqual
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// canonical returns path absolute, cleaned and with symbolic links
// resolved. For a path that does not exist (a worktree already deleted) the
// nearest existing parent is resolved and the rest appended.
func canonical(path string) string {
	path = filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path
	}
	return filepath.Join(canonical(parent), filepath.Base(path))
}

// samePath reports whether a and b name the same location.
func samePath(a, b string) bool {
	return canonical(a) == canonical(b)
}
