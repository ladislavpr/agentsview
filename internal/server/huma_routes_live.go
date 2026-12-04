package server

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"go.kenn.io/agentsview/internal/config"
	"go.kenn.io/agentsview/internal/live"
	"go.kenn.io/agentsview/internal/live/pty"
	"go.kenn.io/agentsview/internal/live/work"
	"go.kenn.io/agentsview/internal/parser"
	"go.kenn.io/agentsview/internal/sessionwatch"
)

func (s *Server) registerLiveRoutes() {
	if s.livePrint == nil {
		s.livePrint = s.newLivePrintRunner()
	}
	if s.builtin == nil {
		s.builtin = s.newLiveBuiltin(liveClaudeDir(s.cfg), pty.Config{})
	}
	if s.live == nil {
		// Scans end with the server's base context. A server without one
		// (tests, embedded use) bounds each scan by its own timeout.
		lifetime := s.baseCtx
		if lifetime == nil {
			lifetime = context.Background()
		}
		// The tracker runs git and gh only while someone watches the
		// live sessions (see live.Monitor).
		s.live = live.NewMonitor(lifetime, s.builtin.source, live.WithWork(work.NewTracker(work.Config{})))
	}
	group := huma.NewGroup(s.api, "/api/v1/live")
	configureRouteGroup(group, "Live")

	s.get(group, "/sessions", "List running Claude Code sessions", s.humaLiveSessions)
	s.stream(group, http.MethodGet, "/events", "Watch running Claude Code sessions", s.humaLiveEvents)
	s.registerLiveTerminalRoutes(group)
	s.registerLiveBuiltinRoutes(group)
	s.registerLiveLifecycleRoutes(group)
}

// liveClaudeDir is Claude Code's configuration directory: the parent of the
// first configured Claude projects directory named "projects", else
// CLAUDE_CONFIG_DIR, else ~/.claude.
func liveClaudeDir(cfg config.Config) string {
	for _, dir := range cfg.ResolveDirs(parser.AgentClaude) {
		if filepath.Base(dir) == "projects" {
			return filepath.Dir(dir)
		}
	}
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".claude"
	}
	return filepath.Join(home, ".claude")
}

// requireLiveSessions answers 503 outside a local, writable archive attached
// to this machine: only there are the running sessions this host's own.
func (s *Server) requireLiveSessions(ctx context.Context) error {
	unavailable := apiError(http.StatusServiceUnavailable, "live sessions are only available from a local daemon")
	if s.db.ReadOnly() {
		return unavailable
	}
	detached, err := s.hostPathsDetached(ctx)
	if err != nil {
		return err
	}
	if detached {
		return unavailable
	}
	return nil
}

func (s *Server) humaLiveSessions(
	ctx context.Context,
	_ *emptyInput,
) (*jsonOutput[live.Snapshot], error) {
	if err := s.requireLiveSessions(ctx); err != nil {
		return nil, err
	}
	snap, err := s.live.Snapshot(ctx)
	if err != nil {
		return nil, internalError("live sessions scan", err)
	}
	return &jsonOutput[live.Snapshot]{Body: snap}, nil
}

// humaLiveEvents streams a "sessions" event with the current snapshot, then
// one each time the snapshot changes, plus the usual heartbeat.
func (s *Server) humaLiveEvents(ctx context.Context, _ *emptyInput) (*huma.StreamResponse, error) {
	if err := s.requireLiveSessions(ctx); err != nil {
		return nil, err
	}
	return &huma.StreamResponse{Body: func(hctx huma.Context) {
		stream, ok := newHumaSSEStream(hctx)
		if !ok {
			writeHumaJSON(hctx, http.StatusInternalServerError,
				apiResponseError{Message: "streaming not supported"})
			return
		}
		ctx, cancel := context.WithCancel(hctx.Context())
		defer cancel()
		updates := s.live.Subscribe(ctx)
		heartbeat := time.NewTicker(sessionwatch.PollInterval * sessionwatch.HeartbeatTicks)
		defer heartbeat.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case snap, ok := <-updates:
				if !ok || !stream.SendJSON("sessions", snap) {
					return
				}
			case <-heartbeat.C:
				if !stream.Send("heartbeat", time.Now().Format(time.RFC3339)) {
					return
				}
			}
		}
	}}, nil
}
