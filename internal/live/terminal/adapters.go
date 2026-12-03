package terminal

import "context"

// adapter drives one terminal app. The controller handles tmux first and
// hands adapters the terminal tab's target (the tmux client's tab in tmux).
type adapter interface {
	// focus brings the session's window and tab to the front and
	// activates the app.
	focus(ctx context.Context, c *Controller, t target) error
	// sendText types text, then presses Enter.
	sendText(ctx context.Context, c *Controller, t target, text string) error
	// sendKey presses a key ValidKey accepted.
	sendKey(ctx context.Context, c *Controller, t target, key string) error
}

// raiser is an adapter that can bring a window to the front without
// activating its app. raise reports whether it did.
type raiser interface {
	raise(ctx context.Context, c *Controller, t target) (bool, error)
}

// adapters maps the live package's terminal app IDs to their adapters.
// macOSOnly marks the adapters that need AppleScript or open(1) for
// everything; kitty and WezTerm need them only for their fallbacks.
var adapters = map[string]struct {
	adapter   adapter
	macOSOnly bool
}{
	"iterm":        {itermAdapter{}, true},
	"terminal-app": {terminalAppAdapter{}, true},
	"cmux":         {cmuxAdapter{}, true},
	"ghostty":      {genericAdapter{}, true},
	"warp":         {genericAdapter{}, true},
	"alacritty":    {genericAdapter{}, true},
	"kitty":        {kittyAdapter{}, false},
	"wezterm":      {weztermAdapter{}, false},
	"builtin":      {builtinAdapter{}, false},
}

// adapterFor returns the adapter for a terminal app ID: ErrNoTerminal for
// an unknown terminal, ErrUnsupported for one this platform cannot drive.
func (c *Controller) adapterFor(app string) (adapter, error) {
	entry, ok := adapters[app]
	if !ok {
		return nil, ErrNoTerminal
	}
	if entry.macOSOnly && !c.macOS {
		return nil, ErrUnsupported
	}
	return entry.adapter, nil
}
