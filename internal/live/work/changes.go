package work

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// editSlack is how much later than the session's last edit of a file it
// may have changed and still count as the session's own: a file changed
// later was changed by someone else since (another session, the user).
const editSlack = 2 * time.Second

// maxOtherPaths caps the other changed files named per repo: enough to
// confirm a commit of them, short enough for a dialog and a typed prompt.
const maxOtherPaths = 20

// unsafeText reports text that is not valid UTF-8 or has a control,
// format (such as a bidirectional override), or line or paragraph
// separator character: in a terminal or the UI those could act or hide
// text. Such text is never put into a prompt typed into a terminal.
func unsafeText(s string) bool {
	return !utf8.ValidString(s) || strings.ContainsFunc(s, func(r rune) bool {
		return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp)
	})
}

// realFile returns path with its directory's symlinks resolved (as git
// reports roots), or "" when the directory is gone.
func (t *Tracker) realFile(path string) string {
	dir := filepath.Dir(path)
	t.mu.Lock()
	resolved, ok := t.realDirs[dir]
	t.mu.Unlock()
	if !ok {
		var err error
		if resolved, err = filepath.EvalSymlinks(dir); err != nil {
			return ""
		}
		t.mu.Lock()
		t.realDirs[dir] = resolved
		t.mu.Unlock()
	}
	return filepath.Join(resolved, filepath.Base(path))
}

// unchangedSince reports whether nobody changed the file after the
// session's last edit of it.
func unchangedSince(path string, editedAt time.Time) bool {
	info, err := os.Stat(path)
	return err == nil && !info.ModTime().After(editedAt.Add(editSlack))
}

// uncommitted returns the uncommitted changes in the repos a session works
// in, split into the session's own (files it edited, unchanged since) and
// the rest (another session's work in the same checkout, files its
// commands generated). Only repos with changes are listed.
func (t *Tracker) uncommitted(ctx context.Context, repos []RepoRef, edited []editedFile) ([]RepoChanges, error) {
	type realEdit struct {
		real string
		at   time.Time
	}
	var edits []realEdit
	for _, e := range edited {
		path := t.realFile(e.path)
		if path != "" && !unsafeText(path) {
			edits = append(edits, realEdit{real: path, at: e.at})
		}
	}

	out := []RepoChanges{}
	for _, repo := range repos {
		changed, err := t.git.changedFiles(ctx, repo.Path)
		if err != nil {
			return nil, err
		}
		if !changed.ok || len(changed.files) == 0 {
			continue
		}
		own := []string{}
		claimed := map[string]bool{}
		// The repo's path goes into the commit prompt too.
		if !unsafeText(repo.Path) {
			for _, e := range edits {
				// An untracked directory is one entry ("dir/"): a file the
				// session created in it counts.
				entry := ""
				for _, f := range changed.files {
					if f == e.real || (strings.HasSuffix(f, string(filepath.Separator)) && strings.HasPrefix(e.real, f)) {
						entry = f
						break
					}
				}
				if entry == "" || !unchangedSince(e.real, e.at) {
					continue
				}
				rel, err := filepath.Rel(repo.Path, e.real)
				if err != nil {
					continue
				}
				own = append(own, rel)
				claimed[entry] = true
			}
		}
		others := 0
		otherPaths := []string{}
		for _, f := range changed.files {
			if claimed[f] {
				continue
			}
			others++
			if len(otherPaths) == maxOtherPaths || unsafeText(f) {
				continue
			}
			if rel, err := filepath.Rel(repo.Path, f); err == nil {
				if strings.HasSuffix(f, string(filepath.Separator)) {
					rel += string(filepath.Separator)
				}
				otherPaths = append(otherPaths, rel)
			}
		}
		out = append(out, RepoChanges{
			Path: repo.Path, Name: repo.Name, Branch: repo.Branch,
			OwnFiles: own, OtherFiles: others, OtherPaths: otherPaths,
		})
	}
	return out, nil
}
