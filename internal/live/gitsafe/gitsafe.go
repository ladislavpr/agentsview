// Package gitsafe holds the options that keep git from running programs a
// repo's own config names, for git commands run in folders whose repo
// config is not trusted: folders named in transcripts, and worktrees a
// session works in.
package gitsafe

import (
	"context"
	"errors"
	"strings"
)

// Args go before every git command. A planted core.fsmonitor would run a
// program on `git status`, and a bare repo planted inside a checkout would
// bring its own config. No optional locks (.git/index.lock) are taken, so
// a read never gets in the way of a session's own git calls, and never
// rewrites the index (which would run a post-index-change hook).
var Args = []string{"-c", "core.fsmonitor=false", "-c", "safe.bareRepository=explicit", "--no-optional-locks"}

// filterKeys are the keys FiltersOff reads: filter drivers, and Git LFS
// extensions, which the user's own LFS driver runs on every file it
// cleans.
const filterKeys = `^(filter|lfs\.extension)\.`

// FilterConfig is the git command whose output FiltersOff reads: every
// key it needs with its scope. It exits with status 1 when there is none.
var FilterConfig = []string{"config", "-z", "--show-scope", "--get-regexp", filterKeys}

// LegacyFilterConfig is FilterConfig for git before 2.26, which has no
// --show-scope: its output goes to FiltersOffAll.
var LegacyFilterConfig = []string{"config", "-z", "--get-regexp", filterKeys}

// StatusArgs follow `status` in a read of a repo's changes.
//   - --ignore-submodules=dirty: git would read the files of each
//     submodule through the submodule's own filter drivers, which
//     FiltersOff does not turn off. A submodule's own changes are left
//     out; one moved to another commit is still listed.
//   - --no-renames: finding renames reads blobs, which in a partial clone
//     fetches them, running the transport the repo's config names. A
//     rename is listed as a deletion and an addition.
var StatusArgs = []string{"--ignore-submodules=dirty", "--no-renames"}

// FiltersOff returns `-c` options that turn off every filter driver the
// repo configures itself, from FilterConfig's output. `git status` runs a
// driver's clean command on files whose index entry is stale; reading the
// config runs nothing. Drivers from the user's global or system config,
// such as Git LFS, stay on: without them every stale large file would
// read as changed. ok is false when the config names a driver the options
// cannot express.
func FiltersOff(config []byte) (args []string, ok bool) {
	// Each key is two NUL-terminated fields: its scope, then the key and
	// its value separated by a newline.
	fields := strings.Split(string(config), "\x00")
	var keys []string
	for i := 0; i+1 < len(fields); i += 2 {
		if scope := fields[i]; scope != "global" && scope != "system" {
			keys = append(keys, fields[i+1])
		}
	}
	return filtersOff(keys)
}

// FiltersOffAll is FiltersOff for LegacyFilterConfig's output, which does
// not tell where a key is set: it turns off every driver, Git LFS too, so
// a large file whose index entry is stale reads as changed.
func FiltersOffAll(config []byte) (args []string, ok bool) {
	var keys []string
	for field := range strings.SplitSeq(string(config), "\x00") {
		if field != "" {
			keys = append(keys, field)
		}
	}
	return filtersOff(keys)
}

// filtersOff turns off the drivers of keys ("<key>\n<value>" each). A Git
// LFS extension set there turns the LFS driver off, which would run it.
func filtersOff(keys []string) (args []string, ok bool) {
	seen := map[string]bool{}
	for _, entry := range keys {
		key, _, _ := strings.Cut(entry, "\n")
		if strings.HasPrefix(key, "lfs.extension.") {
			key = "filter.lfs.clean"
		}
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
		// set.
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

// ReadFiltersOff runs FilterConfig through git and returns FiltersOff's
// options; on git before 2.26, LegacyFilterConfig's with FiltersOffAll.
// ok is false when the config names a driver the options cannot express,
// err set when git failed.
func ReadFiltersOff(
	ctx context.Context, git func(ctx context.Context, args ...string) ([]byte, error),
) (args []string, ok bool, err error) {
	parse := FiltersOff
	out, err := git(ctx, FilterConfig...)
	if exitCode(err) == exitUsage {
		// An option this git does not know: --show-scope.
		parse = FiltersOffAll
		out, err = git(ctx, LegacyFilterConfig...)
	}
	if err != nil {
		if exitCode(err) == 1 {
			// No such keys.
			return nil, true, nil
		}
		return nil, false, err
	}
	args, ok = parse(out)
	return args, ok, nil
}

// exitUsage is git's exit status for an unknown option.
const exitUsage = 129

// exitCode returns the exit status err carries, or -1.
func exitCode(err error) int {
	if coded, ok := errors.AsType[interface {
		error
		ExitCode() int
	}](err); ok {
		return coded.ExitCode()
	}
	return -1
}
