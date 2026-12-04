package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"

	"github.com/danielgtaylor/huma/v2"

	"go.kenn.io/agentsview/internal/live"
	"go.kenn.io/agentsview/internal/live/lifecycle"
	"go.kenn.io/agentsview/internal/live/livecfg"
	"go.kenn.io/agentsview/internal/live/pty"
	"go.kenn.io/agentsview/internal/live/terminal"
	"go.kenn.io/agentsview/internal/parser"
)

// liveLifecycle holds the service that starts, ends and cleans up
// sessions, built from the [live] settings; saving the settings rebuilds
// it.
type liveLifecycle struct {
	mu       sync.RWMutex
	svc      *lifecycle.Service
	settings livecfg.Settings
}

func (l *liveLifecycle) current() (*lifecycle.Service, livecfg.Settings) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.svc, l.settings
}

func (l *liveLifecycle) set(svc *lifecycle.Service, settings livecfg.Settings) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.svc, l.settings = svc, settings
}

// newLivePrintRunner runs claude for summaries: the binary set for Claude
// in the [agent.claude] table, else claude on PATH.
func (s *Server) newLivePrintRunner() *lifecycle.ExecPrintRunner {
	return &lifecycle.ExecPrintRunner{Bin: strings.TrimSpace(s.cfg.Agent[string(parser.AgentClaude)].Binary)}
}

// liveOwnProcesses lists the claude processes the server runs itself, for
// the live scan to leave out.
func (s *Server) liveOwnProcesses() live.OwnProcesses {
	if s.livePrint == nil {
		return nil
	}
	return s.livePrint
}

// liveDataDir is where the live layer keeps its files and finds
// config.toml.
func (s *Server) liveDataDir() string {
	if s.dataDir != "" {
		return s.dataDir
	}
	return s.cfg.DataDir
}

// newLifecycleService builds the lifecycle service for settings. Summaries
// run only when the settings allow them.
func (s *Server) newLifecycleService(settings livecfg.Settings) (*lifecycle.Service, error) {
	cfg := lifecycle.Config{
		Roots:        settings.RepoRoots,
		WorktreeBase: settings.WorktreeDir,
		Sessions:     serverLiveSessions{s},
		Launcher:     liveLauncher{s},
		Closer:       liveLauncher{s},
		DataDir:      s.liveDataDir(),
	}
	if settings.Summaries {
		cfg.Print = s.livePrint
	}
	return lifecycle.New(cfg)
}

// loadLiveLifecycle reads the [live] settings and builds the service. A
// table it cannot use is logged and the defaults apply.
func (s *Server) loadLiveLifecycle() *liveLifecycle {
	settings := livecfg.Defaults()
	if dir := s.liveDataDir(); dir != "" {
		read, _, err := livecfg.Read(livecfg.Path(dir))
		if err != nil {
			log.Printf("live settings: %v; using the defaults", err)
		} else {
			settings = read
		}
	}
	svc, err := s.newLifecycleService(settings)
	if err != nil {
		log.Printf("live settings: %v; using the defaults", err)
		settings = livecfg.Defaults()
		if svc, err = s.newLifecycleService(settings); err != nil {
			// Only a missing home folder fails with the defaults.
			log.Printf("live sessions: %v", err)
		}
	}
	l := &liveLifecycle{}
	l.set(svc, settings)
	return l
}

// liveLauncher opens and closes the tabs of the sessions the lifecycle
// service starts and ends: built-in terminals on the pty host, terminal
// apps and tmux through the terminal controller. It reads the server's
// fields when called, so it follows what the server holds.
type liveLauncher struct{ s *Server }

func (l liveLauncher) Launch(ctx context.Context, plan lifecycle.LaunchPlan) (lifecycle.Launched, error) {
	if plan.Terminal == lifecycle.TerminalBuiltin {
		info, err := l.s.builtin.host.Open(ctx, pty.OpenRequest{Command: plan.ShellCommand(), Cwd: plan.Cwd, Title: plan.Title})
		if err != nil {
			return lifecycle.Launched{}, err
		}
		return lifecycle.Launched{TerminalID: info.ID}, nil
	}
	err := l.s.liveTerminal.OpenTab(ctx, terminal.TabRequest{App: plan.App, Cwd: plan.Cwd, Argv: plan.Argv})
	return lifecycle.Launched{}, err
}

// CloseTerminal closes an ended session's tab: in tmux its pane, in a
// built-in terminal that terminal, else the terminal app's tab where the
// controller can close one.
func (l liveLauncher) CloseTerminal(ctx context.Context, t lifecycle.TerminalTarget) (bool, error) {
	sess := t.Session
	if sess.Terminal.Tmux == nil && sess.Terminal.App == live.TerminalAppBuiltin {
		return sess.Terminal.ID != "" && l.s.builtin.host.Close(sess.Terminal.ID), nil
	}
	return l.s.liveTerminal.CloseTab(ctx, terminal.TabTarget{
		App:  sess.Terminal.App,
		TTY:  t.TTY,
		Tmux: sess.Terminal.Tmux != nil,
	})
}

// registerLiveLifecycleRoutes registers the routes that start, end and
// clean up sessions, their summaries and overrides, and the settings.
func (s *Server) registerLiveLifecycleRoutes(group *huma.Group) {
	if s.liveLifecycle == nil {
		s.liveLifecycle = s.loadLiveLifecycle()
	}
	s.get(group, "/settings", "Get the Live settings", s.humaLiveSettings)
	s.put(group, "/settings", "Save the Live settings", s.humaSaveLiveSettings)
	s.get(group, "/repos", "List the repositories new sessions can start in", s.humaLiveRepos)
	s.postLong(group, "/sessions", "Start a Claude Code session", s.humaLiveCreateSession)
	s.post(group, "/sessions/{id}/close", "End a running session and close its tab", s.humaLiveCloseSession)
	s.post(group, "/sessions/{id}/kill", "End a running session, leaving its tab", s.humaLiveKillSession)
	s.postLong(group, "/sessions/{id}/cleanup", "Remove a session's worktree and branch", s.humaLiveCleanupSession)
	s.post(group, "/sessions/{id}/reattach", "Open a tab on a session's detached tmux session", s.humaLiveReattachSession)
	s.postLong(group, "/summaries", "Summarize running sessions", s.humaLiveSummaries)
	s.get(group, "/meta", "List session title and description overrides", s.humaLiveMeta)
	s.put(group, "/sessions/{id}/meta", "Set a session's title and description", s.humaSetLiveMeta)
}

// lifecycleService returns the service, or 503 outside a local daemon or
// when it could not be built.
func (s *Server) lifecycleService(ctx context.Context) (*lifecycle.Service, livecfg.Settings, error) {
	if err := s.requireLiveSessions(ctx); err != nil {
		return nil, livecfg.Settings{}, err
	}
	svc, settings := s.liveLifecycle.current()
	if svc == nil {
		return nil, settings, apiError(http.StatusServiceUnavailable, "session actions are unavailable: the home folder is unknown")
	}
	return svc, settings, nil
}

func (s *Server) humaLiveSettings(ctx context.Context, _ *emptyInput) (*jsonOutput[livecfg.Settings], error) {
	if err := s.requireLiveSessions(ctx); err != nil {
		return nil, err
	}
	_, settings := s.liveLifecycle.current()
	return &jsonOutput[livecfg.Settings]{Body: settings}, nil
}

type liveSettingsInput struct {
	Body livecfg.Settings
}

// humaSaveLiveSettings writes the [live] table of config.toml, keeping the
// keys it does not know, and rebuilds the lifecycle service from it.
func (s *Server) humaSaveLiveSettings(
	ctx context.Context, in *liveSettingsInput,
) (*jsonOutput[livecfg.Settings], error) {
	if err := s.requireLiveSessions(ctx); err != nil {
		return nil, err
	}
	dir := s.liveDataDir()
	if dir == "" {
		return nil, apiError(http.StatusServiceUnavailable, "the server has no data folder to save settings in")
	}
	settings := in.Body.Normalize()
	if err := settings.Validate(); err != nil {
		return nil, apiError(http.StatusBadRequest, err.Error())
	}
	svc, err := s.newLifecycleService(settings)
	if err != nil {
		return nil, apiError(http.StatusBadRequest, err.Error())
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	_, existing, err := livecfg.Read(livecfg.Path(dir))
	if err != nil {
		return nil, apiError(http.StatusConflict, "the [live] table of config.toml cannot be read; fix or remove it first")
	}
	if err := s.cfg.SaveSettings(map[string]any{livecfg.TableName: settings.Table(existing)}); err != nil {
		return nil, internalError("save live settings", err)
	}
	s.liveLifecycle.set(svc, settings)
	return &jsonOutput[livecfg.Settings]{Body: settings}, nil
}

type liveReposResponse struct {
	Repos           []lifecycle.Repo `json:"repos" doc:"Git repositories under the repository folders, sorted by name"`
	RootsConfigured bool             `json:"roots_configured" doc:"False when no repository folders are set in the Live settings: the list is empty until some are"`
}

func (s *Server) humaLiveRepos(ctx context.Context, _ *emptyInput) (*jsonOutput[liveReposResponse], error) {
	svc, _, err := s.lifecycleService(ctx)
	if err != nil {
		return nil, err
	}
	repos, err := svc.Repos(ctx)
	if errors.Is(err, lifecycle.ErrNoRoots) {
		return &jsonOutput[liveReposResponse]{Body: liveReposResponse{Repos: []lifecycle.Repo{}}}, nil
	}
	if err != nil {
		return nil, liveLifecycleError("list repositories", err)
	}
	if repos == nil {
		repos = []lifecycle.Repo{}
	}
	return &jsonOutput[liveReposResponse]{Body: liveReposResponse{Repos: repos, RootsConfigured: true}}, nil
}

type liveCreateSessionRequest struct {
	Repo       string `json:"repo" minLength:"1" doc:"Path of a repository from GET /api/v1/live/repos"`
	Branch     string `json:"branch,omitempty" doc:"Branch to work on, in its worktree next to the repository (<repo>-<branch>, or in worktree_dir); the worktree and branch are created when missing"`
	BaseBranch string `json:"base_branch,omitempty" doc:"What a new branch starts from; the repository's HEAD when empty"`
	Terminal   string `json:"terminal,omitempty" enum:"builtin,iterm,terminal-app,tmux" doc:"Where the session opens; default_terminal from the Live settings when empty"`
	Tmux       bool   `json:"tmux,omitempty" doc:"Run claude in tmux: a new window of the repository's tmux session when that runs, else a new session. Always on for terminal tmux."`
}

type liveCreateSessionInput struct {
	Body liveCreateSessionRequest
}

// humaLiveCreateSession starts claude in a repository under the configured
// folders, or in a branch's worktree next to it. The server builds the
// command; the client names only the repository and the branch.
func (s *Server) humaLiveCreateSession(
	ctx context.Context, in *liveCreateSessionInput,
) (*createdOutput[lifecycle.Created], error) {
	svc, settings, err := s.lifecycleService(ctx)
	if err != nil {
		return nil, err
	}
	choice := in.Body.Terminal
	if choice == "" {
		choice = settings.DefaultTerminal
	}
	req := lifecycle.CreateRequest{
		RepoPath:   in.Body.Repo,
		Branch:     in.Body.Branch,
		BaseBranch: in.Body.BaseBranch,
		Terminal:   lifecycle.TerminalBuiltin,
		Tmux:       in.Body.Tmux || choice == terminal.AppTmux,
	}
	if choice != lifecycle.TerminalBuiltin {
		req.Terminal, req.App = lifecycle.TerminalApp, choice
	}
	created, err := svc.Create(ctx, req)
	// Here the client named the folder: one outside the repository
	// folders is bad input, not a session the action does not fit.
	for _, bad := range []error{lifecycle.ErrOutsideRoots, lifecycle.ErrNotRepo} {
		if errors.Is(err, bad) {
			return nil, apiError(http.StatusBadRequest, bad.Error())
		}
	}
	if errors.Is(err, lifecycle.ErrNoRoots) {
		return nil, apiErrorWithCode(http.StatusConflict, "no_repo_roots", lifecycle.ErrNoRoots.Error())
	}
	if err != nil {
		return nil, liveLifecycleError("start session", err)
	}
	return &createdOutput[lifecycle.Created]{Status: http.StatusCreated, Body: created}, nil
}

func (s *Server) humaLiveCloseSession(
	ctx context.Context, in *liveSessionInput,
) (*jsonOutput[lifecycle.CloseResult], error) {
	svc, _, err := s.lifecycleService(ctx)
	if err != nil {
		return nil, err
	}
	result, err := svc.Close(ctx, in.ID)
	if err != nil {
		return nil, liveLifecycleError("close session", err)
	}
	return &jsonOutput[lifecycle.CloseResult]{Body: result}, nil
}

func (s *Server) humaLiveKillSession(ctx context.Context, in *liveSessionInput) (*noContentOutput, error) {
	svc, _, err := s.lifecycleService(ctx)
	if err != nil {
		return nil, err
	}
	if err := svc.Kill(ctx, in.ID); err != nil {
		return nil, liveLifecycleError("kill session", err)
	}
	return &noContentOutput{Status: http.StatusNoContent}, nil
}

func (s *Server) humaLiveCleanupSession(
	ctx context.Context, in *liveSessionInput,
) (*jsonOutput[lifecycle.CleanupResult], error) {
	svc, _, err := s.lifecycleService(ctx)
	if err != nil {
		return nil, err
	}
	result, err := svc.Cleanup(ctx, in.ID)
	if err != nil {
		return nil, liveLifecycleError("clean up session", err)
	}
	return &jsonOutput[lifecycle.CleanupResult]{Body: result}, nil
}

type liveReattachRequest struct {
	Terminal string `json:"terminal,omitempty" enum:"builtin,iterm,terminal-app" doc:"Where the new tab opens; default_terminal from the Live settings when empty, the built-in terminal when that is tmux"`
}

type liveReattachInput struct {
	ID   string `path:"id" doc:"Live session ID"`
	Body liveReattachRequest
}

func (s *Server) humaLiveReattachSession(
	ctx context.Context, in *liveReattachInput,
) (*jsonOutput[lifecycle.Launched], error) {
	svc, settings, err := s.lifecycleService(ctx)
	if err != nil {
		return nil, err
	}
	choice := in.Body.Terminal
	if choice == "" {
		choice = settings.DefaultTerminal
	}
	kind, app := lifecycle.TerminalApp, choice
	if choice == lifecycle.TerminalBuiltin || choice == terminal.AppTmux {
		kind, app = lifecycle.TerminalBuiltin, ""
	}
	launched, err := svc.Reattach(ctx, in.ID, kind, app)
	if err != nil {
		return nil, liveLifecycleError("reattach session", err)
	}
	return &jsonOutput[lifecycle.Launched]{Body: launched}, nil
}

type liveSummariesRequest struct {
	IDs []string `json:"ids" minItems:"1" maxItems:"200" doc:"Live session IDs to summarize; IDs no running session has are left out"`
}

type liveSummariesInput struct {
	Body liveSummariesRequest
}

type liveSummariesResponse struct {
	Summaries map[string]lifecycle.SummaryResult `json:"summaries" doc:"Per session ID, its summary or why there is none"`
}

// humaLiveSummaries summarizes sessions with claude -p, which spends
// tokens: only when the settings allow it.
func (s *Server) humaLiveSummaries(
	ctx context.Context, in *liveSummariesInput,
) (*jsonOutput[liveSummariesResponse], error) {
	svc, settings, err := s.lifecycleService(ctx)
	if err != nil {
		return nil, err
	}
	if !settings.Summaries {
		return nil, apiErrorWithCode(http.StatusConflict, "summaries_off", "summaries are off in the Live settings")
	}
	results, err := svc.Summaries(ctx, in.Body.IDs)
	if err != nil {
		return nil, liveLifecycleError("summaries", err)
	}
	return &jsonOutput[liveSummariesResponse]{Body: liveSummariesResponse{Summaries: results}}, nil
}

type liveMetaResponse struct {
	Meta map[string]lifecycle.Meta `json:"meta" doc:"Per Claude Code session ID, the title and description set in place of what discovery found"`
}

func (s *Server) humaLiveMeta(ctx context.Context, _ *emptyInput) (*jsonOutput[liveMetaResponse], error) {
	svc, _, err := s.lifecycleService(ctx)
	if err != nil {
		return nil, err
	}
	if s.liveDataDir() == "" {
		return &jsonOutput[liveMetaResponse]{Body: liveMetaResponse{Meta: map[string]lifecycle.Meta{}}}, nil
	}
	meta, err := svc.Meta().All(ctx)
	if err != nil {
		return nil, liveLifecycleError("session overrides", err)
	}
	if meta == nil {
		meta = map[string]lifecycle.Meta{}
	}
	return &jsonOutput[liveMetaResponse]{Body: liveMetaResponse{Meta: meta}}, nil
}

type liveMetaRequest struct {
	Title       *string `json:"title,omitempty" doc:"Title shown in place of the session's own; empty clears it, absent keeps it"`
	Description *string `json:"description,omitempty" doc:"Description of the session; empty clears it, absent keeps it"`
}

type liveMetaInput struct {
	ID   string `path:"id" doc:"Claude Code session ID"`
	Body liveMetaRequest
}

func (s *Server) humaSetLiveMeta(ctx context.Context, in *liveMetaInput) (*jsonOutput[lifecycle.Meta], error) {
	svc, _, err := s.lifecycleService(ctx)
	if err != nil {
		return nil, err
	}
	if s.liveDataDir() == "" {
		return nil, apiError(http.StatusServiceUnavailable, "the server has no data folder to keep overrides in")
	}
	meta, err := svc.Meta().Set(ctx, in.ID, lifecycle.MetaUpdate{Title: in.Body.Title, Description: in.Body.Description})
	if err != nil {
		return nil, liveLifecycleError("set session overrides", err)
	}
	return &jsonOutput[lifecycle.Meta]{Body: meta}, nil
}

// liveLifecycleStatuses maps the lifecycle service's errors, and those of
// the terminals it opens, to statuses: 400 for bad input, 404 for an
// unknown session, 409 for a session or folder the action does not fit,
// 501 for a terminal this platform cannot open, 503 while the server shuts
// down.
var liveLifecycleStatuses = []struct {
	err    error
	status int
}{
	{lifecycle.ErrInvalidTerminal, http.StatusBadRequest},
	{lifecycle.ErrInvalidTmuxSession, http.StatusBadRequest},
	{lifecycle.ErrBaseWithoutBranch, http.StatusBadRequest},
	{lifecycle.ErrInvalidBranch, http.StatusBadRequest},
	{lifecycle.ErrInvalidSessionID, http.StatusBadRequest},
	{lifecycle.ErrInvalidMeta, http.StatusBadRequest},
	{lifecycle.ErrInvalidIDs, http.StatusBadRequest},
	{lifecycle.ErrNotFound, http.StatusNotFound},
	{lifecycle.ErrEnded, http.StatusConflict},
	{lifecycle.ErrMainCheckout, http.StatusConflict},
	{lifecycle.ErrNotWorktree, http.StatusConflict},
	{lifecycle.ErrWorktreeInUse, http.StatusConflict},
	{lifecycle.ErrOutsideRoots, http.StatusConflict},
	{lifecycle.ErrNotRepo, http.StatusConflict},
	{lifecycle.ErrPathTaken, http.StatusConflict},
	{lifecycle.ErrFolderNotPlain, http.StatusConflict},
	{lifecycle.ErrNotDetached, http.StatusConflict},
	{lifecycle.ErrInvalidTmuxName, http.StatusConflict},
	{lifecycle.ErrTooManyOverrides, http.StatusConflict},
	{lifecycle.ErrMetaUnreadable, http.StatusConflict},
	{terminal.ErrInvalidCommand, http.StatusConflict},
	{pty.ErrBadFolder, http.StatusConflict},
	{terminal.ErrUnsupported, http.StatusNotImplemented},
	{pty.ErrUnsupported, http.StatusNotImplemented},
	{pty.ErrShuttingDown, http.StatusServiceUnavailable},
}

// liveLifecycleError answers a known error with its status and its own
// message, without the wrapping that names the step; anything else is a
// 500 whose cause is only logged.
func liveLifecycleError(name string, err error) error {
	for _, known := range liveLifecycleStatuses {
		if errors.Is(err, known.err) {
			return apiError(known.status, known.err.Error())
		}
	}
	return internalError("live "+name, err)
}
