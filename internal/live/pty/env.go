package pty

import (
	"regexp"
	"strings"
)

// inheritedEnv matches what the server may have inherited from where it was
// started, which would mislead a terminal:
//   - Claude Code's markers for the processes it starts. A session started
//     here would count as a child of that one: Claude Code then saves no
//     transcript, so the session can be neither found nor resumed. The
//     user's own Claude Code settings (CLAUDE_CODE_USE_BEDROCK and the like)
//     stay.
//   - The launching terminal's (tmux refuses to nest; TERM_PROGRAM_VERSION
//     would describe another terminal) and npm's, from `npm run`.
//   - agentsview's own: its auth token and secrets, and the markers of its
//     background and test processes, which an agentsview started in the
//     terminal would misread.
var inheritedEnv = regexp.MustCompile(`^(CLAUDECODE|CLAUDE_PID|CLAUDE_EFFORT|AI_AGENT|` +
	`CLAUDE_CODE_(ENTRYPOINT|EXECPATH|SSE_PORT|TASK_LIST_ID|SESSION_\w+|CHILD_\w+|MESSAGING_\w+)|` +
	`TMUX|TMUX_PANE|TERM_SESSION_ID|TERM_PROGRAM|TERM_PROGRAM_VERSION|ITERM_\w+|LC_TERMINAL(_VERSION)?|` +
	`COLORFGBG|INIT_CWD|npm_\w+|ELECTRON_RUN_AS_NODE|NODE_OPTIONS|AGENTSVIEW_\w+)$`)

// terminalEnv returns the environment a terminal starts with: env without
// what inheritedEnv matches, plus the terminal's own settings.
func terminalEnv(env []string) []string {
	out := make([]string, 0, len(env)+5)
	hasLang := false
	for _, kv := range env {
		name, _, ok := strings.Cut(kv, "=")
		if !ok || name == "" || inheritedEnv.MatchString(name) {
			continue
		}
		switch name {
		case "TERM", "COLORTERM", "DISABLE_AUTO_UPDATE":
			continue
		case "LANG":
			hasLang = true
		}
		out = append(out, kv)
	}
	if !hasLang {
		// An app opened from the Finder gets no locale: the shell and claude
		// would read UTF-8 as bytes.
		out = append(out, "LANG=en_US.UTF-8")
	}
	return append(out,
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
		"TERM_PROGRAM=agentsview",
		// The shell runs one command: oh-my-zsh's update question would
		// hold it up, unseen.
		"DISABLE_AUTO_UPDATE=true",
	)
}
