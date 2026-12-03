package terminal

import "context"

// genericAdapter drives a terminal without a scripting interface (Ghostty,
// Warp, Alacritty): focus activates the app, and text and keys go through
// System Events to whichever of its windows is in front, since nothing
// tells which window shows the session.
type genericAdapter struct{}

func (genericAdapter) focus(ctx context.Context, c *Controller, t target) error {
	return c.command(ctx, "open", "-a", t.appName)
}

func (genericAdapter) sendText(ctx context.Context, c *Controller, t target, text string) error {
	script := withFocusDelay(activateScript(t.appName), systemEventsScript(t.appName, typeTextAction(text)))
	_, err := c.osascript(ctx, script)
	return err
}

func (genericAdapter) sendKey(ctx context.Context, c *Controller, t target, key string) error {
	script := withFocusDelay(activateScript(t.appName), systemEventsScript(t.appName, systemEventsKey(key)))
	_, err := c.osascript(ctx, script)
	return err
}
