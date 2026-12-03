package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var (
	// ErrNoRoots reports that no repository folders are configured yet.
	ErrNoRoots = errors.New("no repository folders are configured")
	// ErrOutsideRoots reports a path outside every configured folder.
	ErrOutsideRoots = errors.New("the path is outside the configured repository folders")
	// ErrNotRepo reports a folder that is not the top of a git
	// repository.
	ErrNotRepo = errors.New("the folder is not the top folder of a git repository")
)

// Repo is a git repository under a configured folder.
type Repo struct {
	// Name is the path below the configured folder: "repo", or
	// "group/repo" one level deeper.
	Name string `json:"name"`
	Path string `json:"path"`
}

// Roots are the configured repository folders, "~" expanded.
type Roots struct {
	roots []string
	base  string
}

// NewRoots expands "~" in roots and base and checks they are absolute.
// Empty entries are skipped; base may be empty.
func NewRoots(roots []string, base, home string) (*Roots, error) {
	r := &Roots{}
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		expanded := ExpandHome(root, home)
		if !filepath.IsAbs(expanded) {
			return nil, fmt.Errorf("lifecycle: repository folder %q is not an absolute path", root)
		}
		r.roots = append(r.roots, filepath.Clean(expanded))
	}
	if strings.TrimSpace(base) != "" {
		expanded := ExpandHome(base, home)
		if !filepath.IsAbs(expanded) {
			return nil, fmt.Errorf("lifecycle: worktree folder %q is not an absolute path", base)
		}
		r.base = filepath.Clean(expanded)
	}
	return r, nil
}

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

// List returns the git repositories directly in each root and, inside a
// root's folders that are not repositories, one level deeper (as in
// root/group/repo). Hidden folders are skipped. Repositories are sorted by
// name; one reachable from two roots is listed once.
func (r *Roots) List(ctx context.Context) ([]Repo, error) {
	if len(r.roots) == 0 {
		return nil, ErrNoRoots
	}
	var repos []Repo
	seen := map[string]bool{}
	add := func(name, path string) {
		if !seen[path] {
			seen[path] = true
			repos = append(repos, Repo{Name: name, Path: path})
		}
	}
	for _, root := range r.roots {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, entry := range subfolders(root) {
			path := filepath.Join(root, entry)
			if isRepo(path) {
				add(entry, path)
				continue
			}
			for _, child := range subfolders(path) {
				if childPath := filepath.Join(path, child); isRepo(childPath) {
					add(entry+"/"+child, childPath)
				}
			}
		}
	}
	slices.SortFunc(repos, func(a, b Repo) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.Path, b.Path)
	})
	return repos, nil
}

// subfolders lists the folders in dir that are not hidden, following
// symbolic links. An unreadable dir has none.
func subfolders(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		info, err := os.Stat(filepath.Join(dir, e.Name()))
		if err != nil || !info.IsDir() {
			continue
		}
		names = append(names, e.Name())
	}
	return names
}

// isRepo reports whether dir is the top of a git checkout: it has a .git
// folder, or a .git file as a linked worktree has.
func isRepo(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}

// inRepoRoot reports whether path (canonical) is a configured root or
// inside one.
func (r *Roots) inRepoRoot(path string) bool {
	for _, root := range r.roots {
		if within(path, canonical(root), true) {
			return true
		}
	}
	return false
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
