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
	"go.kenn.io/agentsview/internal/live/approval"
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
		s.live = live.NewMonitor(lifetime, s.builtin.recorded(s.builtin.source), live.WithWork(work.NewTracker(work.Config{})))
	}
	if s.liveAgent == nil {
		s.liveAgent = newLiveAgent()
	}
	if s.liveLegacyDir == "" {
		s.liveLegacyDir = defaultLiveLegacyDir()
	}
	group := huma.NewGroup(s.api, "/api/v1/live")
	configureRouteGroup(group, "Live")

	s.get(group, "/sessions", "List running Claude Code sessions", s.humaLiveSessions)
	s.stream(group, http.MethodGet, "/events", "Watch running Claude Code sessions", s.humaLiveEvents)
	s.registerLiveTerminalRoutes(group)
	s.registerLiveBuiltinRoutes(group)
	s.registerLiveLifecycleRoutes(group)
	s.registerLiveAgentRoutes(group)
	s.registerLiveImportRoutes(group)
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

// liveLocalOnlyMessage explains the 403 of a route that starts commands on
// this machine or types into them.
const liveLocalOnlyMessage = "built-in terminals and typing into sessions are only available to this machine's own app: open agentsview at localhost"

// localCallerKey marks, in a request's context, whether the request came
// straight from this machine (see withLocalCaller).
type localCallerKey struct{}

// withLocalCaller notes on each request whether it came straight from this
// machine: a direct loopback connection without a proxy's forwarding header
// (isLocalhostRequest), addressed to a loopback host. A non-loopback Host
// means the server was reached by a LAN or public name, through
// `--host 0.0.0.0` or a proxy, even when the connection itself is local.
func withLocalCaller(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		local := isLocalhostRequest(r) && isLoopbackHTTPHost(r.Host)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), localCallerKey{}, local)))
	})
}

// requireLocalLiveCaller answers 403 unless the request came straight from
// this machine (withLocalCaller). A route that starts a command, or types
// into or drives a running one, calls it first: an auth token, an allowed
// subnet or another OS user reaching the server by a LAN name must not get
// a shell. There is no remote opt-in. A context without the mark, which no
// request through Handler has, is refused.
func requireLocalLiveCaller(ctx context.Context) error {
	if local, _ := ctx.Value(localCallerKey{}).(bool); local {
		return nil
	}
	return apiError(http.StatusForbidden, liveLocalOnlyMessage)
}

// requireLiveControl gates what starts or drives a command: a caller on this
// machine (requireLocalLiveCaller), then a local daemon
// (requireLiveSessions).
func (s *Server) requireLiveControl(ctx context.Context) error {
	if err := requireLocalLiveCaller(ctx); err != nil {
		return err
	}
	return s.requireLiveSessions(ctx)
}

// liveLocalOnly is a route option that refuses, with 403, the callers
// requireLocalLiveCaller refuses, before the request body is read.
func (s *Server) liveLocalOnly(op *huma.Operation) {
	op.Middlewares = append(op.Middlewares, func(ctx huma.Context, next func(huma.Context)) {
		if requireLocalLiveCaller(ctx.Context()) != nil {
			_ = huma.WriteErr(s.api, ctx, http.StatusForbidden, liveLocalOnlyMessage)
			return
		}
		next(ctx)
	})
}

// postLocal registers a POST route that only callers on this machine may
// use (liveLocalOnly).
func (s *Server) postLocal[I, O any](
	group *huma.Group, path, summary string,
	handler func(context.Context, *I) (*O, error),
) {
	registerRoute(group, http.MethodPost, path, summary, handler, s.humaTimeout(), s.liveLocalOnly)
}

// deleteLocal registers a DELETE route that only callers on this machine
// may use (liveLocalOnly).
func (s *Server) deleteLocal[I, O any](
	group *huma.Group, path, summary string,
	handler func(context.Context, *I) (*O, error),
) {
	registerRoute(group, http.MethodDelete, path, summary, handler, s.humaTimeout(), s.liveLocalOnly)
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
// one each time the snapshot changes, plus the usual heartbeat. A caller on
// this machine also gets an "approvals" event with the agent requests
// waiting for the user (as GET /approvals), at once and on each change:
// while it listens, agents' requests can be asked about.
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
		// A nil channel never delivers: other callers get no approvals.
		var approvals <-chan []approval.Pending
		if requireLocalLiveCaller(ctx) == nil {
			approvals = s.liveAgent.approvals.Subscribe(ctx)
		}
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
			case list, ok := <-approvals:
				if !ok || !stream.SendJSON("approvals", liveApprovalsResponse{Approvals: list}) {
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
