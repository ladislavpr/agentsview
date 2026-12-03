package terminal

import (
	"context"
	"errors"
	"fmt"

	"go.kenn.io/agentsview/internal/live/pty"
)

// builtinKeys maps named keys to what a terminal sends for them; letters
// and digits are sent as they are.
var builtinKeys = map[string]string{
	"return": "\r", "escape": "\x1b", "up": "\x1b[A", "down": "\x1b[B", "tab": "\t", "space": " ",
}

// builtinAdapter types into the server's own built-in terminals, found by
// the session's tty. Focus and Raise never reach it: the controller answers
// them with the terminal's ID for the app to show.
type builtinAdapter struct{}

func (builtinAdapter) focus(context.Context, *Controller, target) error {
	return ErrUnsupported
}

func (builtinAdapter) sendText(ctx context.Context, c *Controller, t target, text string) error {
	id, err := c.builtinTerminal(t)
	if err != nil {
		return err
	}
	// As tmux does: the text, a pause so it does not read as a paste, then
	// Return.
	if err := c.writeBuiltin(ctx, id, text); err != nil {
		return err
	}
	if err := c.sleep(ctx, submitPause); err != nil {
		return err
	}
	return c.writeBuiltin(ctx, id, "\r")
}

func (builtinAdapter) sendKey(ctx context.Context, c *Controller, t target, key string) error {
	id, err := c.builtinTerminal(t)
	if err != nil {
		return err
	}
	data, ok := builtinKeys[key]
	if !ok {
		data = key
	}
	return c.writeBuiltin(ctx, id, data)
}

func (c *Controller) writeBuiltin(ctx context.Context, id, data string) error {
	err := c.builtin.Write(ctx, id, []byte(data))
	switch {
	case err == nil:
		return nil
	case errors.Is(err, pty.ErrEnded), errors.Is(err, pty.ErrNotFound):
		return ErrEnded
	default:
		return fmt.Errorf("terminal: built-in terminal: %w", err)
	}
}
