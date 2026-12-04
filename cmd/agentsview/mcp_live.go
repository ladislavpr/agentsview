package main

import (
	"context"
	"errors"

	"go.kenn.io/agentsview/internal/service"
)

// SupportsLive: the live tools reach this machine's sessions through its
// writable daemon, the one MCP starts on demand. A read-only daemon serves
// an archive, not this machine's running sessions.
func (s *mcpDaemonService) SupportsLive(ctx context.Context) bool {
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()
	runtime := FindDaemonRuntime(ctx, cfg.DataDir, cfg.AuthToken)
	return runtime == nil || !runtime.ReadOnly
}

func (s *mcpDaemonService) LiveSessions(ctx context.Context) ([]service.LiveSession, error) {
	return mcpLiveCall(ctx, s, func(ls service.LiveService) ([]service.LiveSession, error) {
		return ls.LiveSessions(ctx)
	})
}

func (s *mcpDaemonService) FocusLiveSession(ctx context.Context, id string) (*service.LiveFocus, error) {
	return mcpLiveCall(ctx, s, func(ls service.LiveService) (*service.LiveFocus, error) {
		return ls.FocusLiveSession(ctx, id)
	})
}

func (s *mcpDaemonService) ResumeLiveSession(ctx context.Context, id string) (*service.LiveResume, error) {
	return mcpLiveCall(ctx, s, func(ls service.LiveService) (*service.LiveResume, error) {
		return ls.ResumeLiveSession(ctx, id)
	})
}

// mcpLiveCall runs a live call on the selected daemon.
func mcpLiveCall[T any](
	ctx context.Context, s *mcpDaemonService,
	call func(service.LiveService) (T, error),
) (T, error) {
	return mcpDaemonCall(ctx, s, func(svc service.SessionService) (T, error) {
		ls, ok := svc.(service.LiveService)
		if !ok {
			var zero T
			return zero, errors.New("daemon backend does not serve live sessions")
		}
		return call(ls)
	})
}
