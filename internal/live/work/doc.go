// Package work tells what each live Claude Code session works on: the
// repos it changed (with their branches), its uncommitted changes, the
// branches with commits no open pull request contains, and its pull
// requests with their GitHub status. It also builds the prompts of the
// next actions a session can be asked to take (commit, open a pull
// request, fix one, merge one).
//
// The work is read from the session's transcript (and its subagents'),
// incrementally, then checked against git and GitHub. git and gh run
// through injected runners with timeouts, without a shell; a missing or
// logged-out gh only means no pull request status. Nothing here logs
// prompts, paths or transcript content.
package work
