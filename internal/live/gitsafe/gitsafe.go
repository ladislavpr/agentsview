// Package gitsafe holds the options that keep git from running programs a
// repo's own config names, for git commands run in folders whose repo
// config is not trusted: folders named in transcripts, and worktrees a
// session works in.
package gitsafe

import "strings"

// Args go before every git command. A planted core.fsmonitor would run a
// program on `git status`, and a bare repo planted inside a checkout would
// bring its own config. No optional locks (.git/index.lock) are taken, so
// a read never gets in the way of a session's own git calls, and never
// rewrites the index (which would run a post-index-change hook).
var Args = []string{"-c", "core.fsmonitor=false", "-c", "safe.bareRepository=explicit", "--no-optional-locks"}

// FilterConfig is the git command whose output FiltersOff reads: every
// filter.* key with its scope. It exits with status 1 when there is none.
var FilterConfig = []string{"config", "-z", "--show-scope", "--get-regexp", `^filter\.`}

// StatusArgs follow `status` in a read of a repo's changes. git would
// read the files of each submodule through the submodule's own filter
// drivers, which FiltersOff does not turn off: a submodule's own changes
// are left out, and one moved to another commit is still listed.
var StatusArgs = []string{"--ignore-submodules=dirty"}

// FiltersOff returns `-c` options that turn off every filter driver the
// repo configures itself, from FilterConfig's output. `git status` runs a
// driver's clean command on files whose index entry is stale; reading the
// config runs nothing. Drivers from the user's global or system config,
// such as Git LFS, stay on: without them every stale large file would
// read as changed. ok is false when the config names a driver the options
// cannot express.
func FiltersOff(config []byte) (args []string, ok bool) {
	seen := map[string]bool{}
	// Each key is two NUL-terminated fields: its scope, then the key and
	// its value separated by a newline.
	fields := strings.Split(string(config), "\x00")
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
