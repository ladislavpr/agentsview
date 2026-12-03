package pty

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestTerminalEnv(t *testing.T) {
	tests := []struct {
		name string
		in   []string
		want []string
	}{
		{
			name: "drops what the server inherited and keeps the user's settings",
			in: []string{
				"PATH=/usr/bin",
				"LANG=cs_CZ.UTF-8",
				"ELECTRON_RUN_AS_NODE=1",
				"NODE_OPTIONS=--x",
				"CLAUDECODE=1",
				"CLAUDE_CODE_CHILD_SESSION=1",
				"CLAUDE_CODE_SESSION_ID=x",
				"CLAUDE_CODE_ENTRYPOINT=cli",
				"TMUX=/tmp/tmux-1/default,1,0",
				"TMUX_PANE=%1",
				"ITERM_SESSION_ID=w0t0p0",
				"TERM_PROGRAM=iTerm.app",
				"TERM_PROGRAM_VERSION=3.5",
				"TERM=screen",
				"npm_lifecycle_event=dev",
				"AGENTSVIEW_AUTH_TOKEN=secret",
				"AGENTSVIEW_GITHUB_TOKEN=secret",
				"AGENTSVIEW_BACKGROUND_CHILD=1",
				"CLAUDE_CODE_USE_BEDROCK=1",
				"MY_AGENTSVIEW_NOTE=kept",
			},
			want: []string{
				"PATH=/usr/bin",
				"LANG=cs_CZ.UTF-8",
				"CLAUDE_CODE_USE_BEDROCK=1",
				"MY_AGENTSVIEW_NOTE=kept",
				"TERM=xterm-256color",
				"COLORTERM=truecolor",
				"TERM_PROGRAM=agentsview",
				"DISABLE_AUTO_UPDATE=true",
			},
		},
		{
			name: "gives a UTF-8 locale when there is none",
			in:   []string{"PATH=/usr/bin", "malformed"},
			want: []string{
				"PATH=/usr/bin",
				"LANG=en_US.UTF-8",
				"TERM=xterm-256color",
				"COLORTERM=truecolor",
				"TERM_PROGRAM=agentsview",
				"DISABLE_AUTO_UPDATE=true",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, terminalEnv(tt.in))
		})
	}
}

func TestEnvValue(t *testing.T) {
	env := []string{"SHELL=/bin/bash", "SHELLX=no", "SHELL=/bin/zsh"}
	assert.Equal(t, "/bin/zsh", envValue(env, "SHELL"), "the last value wins, as exec does")
	assert.Empty(t, envValue(env, "HOME"))
}
