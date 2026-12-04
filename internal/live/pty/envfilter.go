package pty

import (
	"slices"
	"strings"
)

// WithoutInherited returns env without the variables a terminal must not
// inherit from the server (see inheritedEnv): Claude Code's markers, the
// launching terminal's, and agentsview's own, its auth token among them.
// Processes the server starts outside a built-in terminal that run claude
// or outlive the server use it too.
func WithoutInherited(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return inheritedEnv.MatchString(name)
	})
}

// InheritedNames returns the sorted names of the variables in env that
// WithoutInherited drops, for a shell command that unsets them.
func InheritedNames(env []string) []string {
	var names []string
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if inheritedEnv.MatchString(name) && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}
