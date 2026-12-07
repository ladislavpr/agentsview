package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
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
// it. What the service keeps (summaries, overrides, the worktrees it made
// and their turns) is built once here and shared by every rebuild, so a
// save neither forgets it nor lets two services act on one worktree.
type liveLifecycle struct {
	summarizer *lifecycle.Summarizer
	// meta is nil without a data dir.
	meta      *lifecycle.MetaStore
	worktrees *lifecycle.WorktreeRecords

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

// newLifecycleService builds the lifecycle service for settings over l's
// shared parts. The summaries route runs summaries only when the settings
// allow them.
func (s *Server) newLifecycleService(l *liveLifecycle, settings livecfg.Settings) (*lifecycle.Service, error) {
	return lifecycle.New(lifecycle.Config{
		WorktreeBase: settings.WorktreeDir,
		Sessions:     serverLiveSessions{s},
		Launcher:     liveLauncher{s},
		Closer:       liveLauncher{s},
		Summarizer:   l.summarizer,
		Meta:         l.meta,
		Worktrees:    l.worktrees,
		Fresh:        liveFreshScan{s},
	})
}

// loadLiveLifecycle reads the [live] settings and builds the service. A
// table it cannot use is logged and the defaults apply.
func (s *Server) loadLiveLifecycle() *liveLifecycle {
	l := &liveLifecycle{
		summarizer: lifecycle.NewSummarizer(s.livePrint),
		worktrees:  lifecycle.NewWorktreeRecords(s.liveDataDir()),
	}
	if dir := s.liveDataDir(); dir != "" {
		l.meta = lifecycle.NewMetaStore(dir)
	}
	settings := livecfg.Defaults()
	if dir := s.liveDataDir(); dir != "" {
		read, _, err := livecfg.Read(livecfg.Path(dir))
		if err != nil {
			log.Printf("live settings: %v; using the defaults", err)
		} else {
			settings = read
		}
	}
	svc, err := s.newLifecycleService(l, settings)
	if err != nil {
		log.Printf("live settings: %v; using the defaults", err)
		settings = livecfg.Defaults()
		if svc, err = s.newLifecycleService(l, settings); err != nil {
			// Only a missing home folder fails with the defaults.
			log.Printf("live sessions: %v", err)
		}
	}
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
	// The settings name folders on this machine, and the other routes
	// start, end or delete work there: only this machine's own app may use
	// them (liveLocalOnly). The overrides stay readable like the sessions.
	local, timeout := s.liveLocalOnly, s.humaTimeout()
	registerRoute(group, http.MethodGet, "/settings", "Get the Live settings", s.humaLiveSettings, timeout, local)
	registerRoute(group, http.MethodPut, "/settings", "Save the Live settings", s.humaSaveLiveSettings, timeout, local)
	registerRoute(group, http.MethodGet, "/folders", "List the folders recent sessions ran in", s.humaLiveFolders, timeout, local)
	registerRoute(group, http.MethodPost, "/sessions", "Start a Claude Code session", s.humaLiveCreateSession, local)
	s.postLocal(group, "/sessions/{id}/close", "End a running session and close its tab", s.humaLiveCloseSession)
	s.postLocal(group, "/sessions/{id}/kill", "End a running session, leaving its tab", s.humaLiveKillSession)
	registerRoute(group, http.MethodPost, "/sessions/{id}/cleanup", "Remove a session's worktree and branch", s.humaLiveCleanupSession, local)
	registerRoute(group, http.MethodGet, "/sessions/{id}/worktree", "Get the worktree the app made that a session ran in", s.humaLiveSessionWorktree, timeout, local)
	s.postLocal(group, "/sessions/{id}/reattach", "Open a tab on a session's detached tmux session", s.humaLiveReattachSession)
	registerRoute(group, http.MethodPost, "/summaries", "Summarize running sessions", s.humaLiveSummaries, local)
	s.get(group, "/meta", "List session title and description overrides", s.humaLiveMeta)
	registerRoute(group, http.MethodPut, "/sessions/{id}/meta", "Set a session's title and description", s.humaSetLiveMeta, timeout, local)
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
	settings, err := s.updateLiveSettings(func(livecfg.Settings, map[string]any) (livecfg.Settings, error) {
		return in.Body, nil
	})
	if err != nil {
		return nil, err
	}
	return &jsonOutput[livecfg.Settings]{Body: settings}, nil
}

// updateLiveSettings writes the [live] table of config.toml with the
// settings change returns from the ones the file holds and its table as
// read, keeping the keys it does not know, and rebuilds the lifecycle
// service from them. Errors are API errors: 503 without a data folder,
// 400 for settings it refuses, 409 for a table it cannot read.
func (s *Server) updateLiveSettings(
	change func(current livecfg.Settings, table map[string]any) (livecfg.Settings, error),
) (livecfg.Settings, error) {
	dir := s.liveDataDir()
	if dir == "" {
		return livecfg.Settings{}, apiError(http.StatusServiceUnavailable, "the server has no data folder to save settings in")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, existing, err := livecfg.Read(livecfg.Path(dir))
	if err != nil {
		return livecfg.Settings{}, apiError(http.StatusConflict, "the [live] table of config.toml cannot be read; fix or remove it first")
	}
	settings, err := change(current, existing)
	if err != nil {
		return livecfg.Settings{}, err
	}
	settings = settings.Normalize()
	if err := settings.Validate(); err != nil {
		return livecfg.Settings{}, apiError(http.StatusBadRequest, err.Error())
	}
	svc, err := s.newLifecycleService(s.liveLifecycle, settings)
	if err != nil {
		return livecfg.Settings{}, apiError(http.StatusBadRequest, err.Error())
	}
	if err := s.cfg.SaveSettings(map[string]any{livecfg.TableName: settings.Table(existing)}); err != nil {
		return livecfg.Settings{}, internalError("save live settings", err)
	}
	s.liveLifecycle.set(svc, settings)
	return settings, nil
}

const (
	// liveFoldersShown is how many recent folders GET /live/folders
	// lists.
	liveFoldersShown = 30
	// liveFoldersRead is how many the archive is asked for: some may be
	// gone from this disk, or another machine's.
	liveFoldersRead = 200
)

// recentFolders is the archive's list of the folders sessions ran in; the
// SQLite archive has it, which a live daemon always has.
type recentFolders interface {
	RecentFolders(ctx context.Context, machines []string, limit int) ([]string, error)
}

type liveFoldersResponse struct {
	Folders []string `json:"folders" doc:"Folders on this machine that sessions ran in, the most recently active first"`
}

// localMachineKeys lists the machine values this machine's sessions carry
// in the archive: its identity, "local" and "" from before it had one, and
// the former keys recorded as its aliases.
func (s *Server) localMachineKeys(ctx context.Context) ([]string, error) {
	local := s.localMachineName()
	keys := []string{"", "local", local}
	aliases, err := s.db.GetMachineAliases(ctx)
	if err != nil {
		return nil, err
	}
	for former, canonical := range aliases {
		if canonical == local {
			keys = append(keys, former)
		}
	}
	return keys, nil
}

// humaLiveFolders lists the folders recent sessions of this machine ran
// in that still exist and that a new session can start in, for the
// new-session folder field to suggest.
func (s *Server) humaLiveFolders(ctx context.Context, _ *emptyInput) (*jsonOutput[liveFoldersResponse], error) {
	if err := s.requireLiveSessions(ctx); err != nil {
		return nil, err
	}
	folders := []string{}
	archive, ok := s.db.(recentFolders)
	if !ok {
		return &jsonOutput[liveFoldersResponse]{Body: liveFoldersResponse{Folders: folders}}, nil
	}
	machines, err := s.localMachineKeys(ctx)
	if err != nil {
		return nil, internalError("live folders", err)
	}
	recent, err := archive.RecentFolders(ctx, machines, liveFoldersRead)
	if err != nil {
		return nil, internalError("live folders", err)
	}
	for _, folder := range recent {
		if len(folders) == liveFoldersShown {
			break
		}
		if !lifecycle.PlainPath(folder) {
			continue
		}
		if info, err := os.Stat(folder); err == nil && info.IsDir() {
			folders = append(folders, folder)
		}
	}
	return &jsonOutput[liveFoldersResponse]{Body: liveFoldersResponse{Folders: folders}}, nil
}

type liveCreateSessionRequest struct {
	Folder     string `json:"folder" minLength:"1" doc:"Folder to start in: an absolute path, or one under ~ (your home folder)"`
	Branch     string `json:"branch,omitempty" doc:"Branch to work on, in its worktree next to the folder's git repository (<repo>-<branch>, or in worktree_dir); the worktree and branch are created when missing"`
	BaseBranch string `json:"base_branch,omitempty" doc:"What a new branch starts from; the repository's HEAD when empty"`
	Terminal   string `json:"terminal,omitempty" enum:"builtin,iterm,terminal-app,tmux" doc:"Where the session opens; default_terminal from the Live settings when empty"`
	Tmux       bool   `json:"tmux,omitempty" doc:"Run claude in tmux: a new window of the folder's tmux session (the repository's for a branch) when that runs, else a new session. Always on for terminal tmux."`
}

type liveCreateSessionInput struct {
	Body liveCreateSessionRequest
}

// humaLiveCreateSession starts claude in a folder, or in a branch's
// worktree next to the folder's repository. The server builds the command;
// the client names only the folder and the branch.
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
		Folder:     in.Body.Folder,
		Branch:     in.Body.Branch,
		BaseBranch: in.Body.BaseBranch,
		Terminal:   lifecycle.TerminalBuiltin,
		Tmux:       in.Body.Tmux || choice == terminal.AppTmux,
	}
	if choice != lifecycle.TerminalBuiltin {
		req.Terminal, req.App = lifecycle.TerminalApp, choice
	}
	created, err := svc.Create(ctx, req)
	// Here the client named the folder: a missing one, or one outside a
	// repository for a branch, is bad input, not a session the action
	// does not fit.
	for _, bad := range []error{lifecycle.ErrNotFolder, lifecycle.ErrNotRepo, lifecycle.ErrFolderNotPlain} {
		if errors.Is(err, bad) {
			return nil, apiError(http.StatusBadRequest, bad.Error())
		}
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

type liveCleanupRequest struct {
	ExpectedPath string `json:"expected_path,omitempty" doc:"The worktree folder the user confirmed removing; 409 path_changed, with the folder the server would remove, when the session's worktree is another one. Send it: without it the check is skipped."`
	Force        bool   `json:"force,omitempty" doc:"Remove the worktree (and delete the branch) even when uncommitted changes or unpushed commits would be lost; without it that is 409 would_lose_work with their counts"`
}

type liveCleanupInput struct {
	ID   string `path:"id" doc:"Live session ID"`
	Body *liveCleanupRequest
}

func (s *Server) humaLiveCleanupSession(
	ctx context.Context, in *liveCleanupInput,
) (*jsonOutput[lifecycle.CleanupResult], error) {
	svc, _, err := s.lifecycleService(ctx)
	if err != nil {
		return nil, err
	}
	var req lifecycle.CleanupRequest
	if in.Body != nil {
		req = lifecycle.CleanupRequest{ExpectedPath: in.Body.ExpectedPath, Force: in.Body.Force}
	}
	result, err := svc.Cleanup(ctx, in.ID, req)
	if errors.Is(err, lifecycle.ErrNotFound) {
		// Its claude has ended: the archive has the folder it ran in.
		if folder := s.archivedSessionFolder(ctx, in.ID); folder != "" {
			result, err = svc.CleanupEnded(ctx, folder, req)
		}
	}
	if err != nil {
		return nil, liveCleanupError(err)
	}
	return &jsonOutput[lifecycle.CleanupResult]{Body: result}, nil
}

// archivedSessionFolder is the working directory the archive has for a
// session; "" when it has none.
func (s *Server) archivedSessionFolder(ctx context.Context, id string) string {
	session, err := s.db.GetSession(ctx, id)
	if err != nil || session == nil {
		return ""
	}
	return session.Cwd
}

type liveSessionWorktreeInput struct {
	ID string `path:"id" doc:"Session ID"`
}

// humaLiveSessionWorktree names the worktree the app made that a session
// ran in, for cleaning it up after the session ended: from the folder the
// archive has for the session and the app's own records, without running
// git there.
func (s *Server) humaLiveSessionWorktree(
	ctx context.Context, in *liveSessionWorktreeInput,
) (*jsonOutput[lifecycle.AppWorktree], error) {
	svc, _, err := s.lifecycleService(ctx)
	if err != nil {
		return nil, err
	}
	folder := s.archivedSessionFolder(ctx, in.ID)
	if folder == "" {
		return nil, huma.Error404NotFound("the archive has no folder for this session")
	}
	worktree, ok, err := svc.EndedWorktree(folder)
	if err != nil {
		return nil, liveLifecycleError("find session worktree", err)
	}
	if !ok {
		return nil, huma.Error404NotFound("the session ran in no worktree the app made")
	}
	return &jsonOutput[lifecycle.AppWorktree]{Body: worktree}, nil
}

// liveCleanupConflict is a 409 of the cleanup route that tells the client
// what to confirm: the worktree the server would remove (path_changed),
// or what removing it would lose (would_lose_work).
type liveCleanupConflict struct {
	Code            string `json:"code"`
	Message         string `json:"error"`
	Path            string `json:"path,omitempty"`
	Uncommitted     *int   `json:"uncommitted,omitempty"`
	UnpushedCommits *int   `json:"unpushed_commits,omitempty"`
}

func (e *liveCleanupConflict) Error() string  { return e.Message }
func (e *liveCleanupConflict) GetStatus() int { return http.StatusConflict }

func liveCleanupError(err error) error {
	if lost, ok := errors.AsType[*lifecycle.LostWorkError](err); ok {
		return &liveCleanupConflict{
			Code:            "would_lose_work",
			Message:         lifecycle.ErrWouldLoseWork.Error(),
			Uncommitted:     &lost.Uncommitted,
			UnpushedCommits: &lost.UnpushedCommits,
		}
	}
	if changed, ok := errors.AsType[*lifecycle.PathChangedError](err); ok {
		return &liveCleanupConflict{Code: "path_changed", Message: lifecycle.ErrPathChanged.Error(), Path: changed.Path}
	}
	return liveLifecycleError("clean up session", err)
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
	// OnDemand marks a request the user asked for: the Summarize button.
	OnDemand bool `json:"on_demand,omitempty" doc:"The user asked for these summaries; they are made even while the Live settings leave automatic summaries off"`
}

type liveSummariesInput struct {
	Body liveSummariesRequest
}

type liveSummariesResponse struct {
	Summaries map[string]lifecycle.SummaryResult `json:"summaries" doc:"Per session ID, its summary or why there is none"`
}

// humaLiveSummaries summarizes sessions with claude -p, which spends
// tokens: only when the settings allow it or the user asked for them.
func (s *Server) humaLiveSummaries(
	ctx context.Context, in *liveSummariesInput,
) (*jsonOutput[liveSummariesResponse], error) {
	svc, settings, err := s.lifecycleService(ctx)
	if err != nil {
		return nil, err
	}
	if !settings.Summaries && !in.Body.OnDemand {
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
	if svc.Meta() == nil {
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
	if svc.Meta() == nil {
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
	{lifecycle.ErrBaseWithoutBranch, http.StatusBadRequest},
	{lifecycle.ErrInvalidBranch, http.StatusBadRequest},
	{lifecycle.ErrInvalidSessionID, http.StatusBadRequest},
	{lifecycle.ErrInvalidMeta, http.StatusBadRequest},
	{lifecycle.ErrInvalidIDs, http.StatusBadRequest},
	{lifecycle.ErrNotFound, http.StatusNotFound},
	{lifecycle.ErrEnded, http.StatusConflict},
	{lifecycle.ErrStillRunning, http.StatusConflict},
	{lifecycle.ErrMainCheckout, http.StatusConflict},
	{lifecycle.ErrNotWorktree, http.StatusConflict},
	{lifecycle.ErrWorktreeInUse, http.StatusConflict},
	{lifecycle.ErrNotRepo, http.StatusConflict},
	{lifecycle.ErrPathTaken, http.StatusConflict},
	{lifecycle.ErrFolderNotPlain, http.StatusConflict},
	{lifecycle.ErrNotDetached, http.StatusConflict},
	{lifecycle.ErrInvalidTmuxName, http.StatusConflict},
	{lifecycle.ErrTooManyOverrides, http.StatusConflict},
	{lifecycle.ErrMetaUnreadable, http.StatusConflict},
	{lifecycle.ErrNotAppWorktree, http.StatusConflict},
	{lifecycle.ErrRecentlyStarted, http.StatusConflict},
	{lifecycle.ErrRecordsUnreadable, http.StatusConflict},
	{lifecycle.ErrBranchExists, http.StatusConflict},
	{lifecycle.ErrBranchCheckedOut, http.StatusConflict},
	{lifecycle.ErrSubmodules, http.StatusConflict},
	{lifecycle.ErrUnsafeFilter, http.StatusConflict},
	{terminal.ErrInvalidCommand, http.StatusConflict},
	{pty.ErrBadFolder, http.StatusConflict},
	{terminal.ErrUnsupported, http.StatusNotImplemented},
	{pty.ErrUnsupported, http.StatusNotImplemented},
	{pty.ErrShuttingDown, http.StatusServiceUnavailable},
}

// liveLifecycleCodes name the errors a client acts on differently from
// the others.
var liveLifecycleCodes = map[error]string{
	lifecycle.ErrNotAppWorktree:   "not_app_worktree",
	lifecycle.ErrRecentlyStarted:  "recently_started",
	lifecycle.ErrWorktreeInUse:    "worktree_in_use",
	lifecycle.ErrBranchExists:     "branch_exists",
	lifecycle.ErrBranchCheckedOut: "branch_checked_out",
	lifecycle.ErrSubmodules:       "worktree_has_submodules",
}

// liveLifecycleError answers a known error with its status, code and its
// own message, without the wrapping that names the step; anything else is
// a 500 whose cause is only logged.
func liveLifecycleError(name string, err error) error {
	for _, known := range liveLifecycleStatuses {
		if errors.Is(err, known.err) {
			if code := liveLifecycleCodes[known.err]; code != "" {
				return apiErrorWithCode(known.status, code, known.err.Error())
			}
			return apiError(known.status, known.err.Error())
		}
	}
	return internalError("live "+name, err)
}

// liveFreshScan scans the running sessions now, past the monitor's cached
// snapshot, for the last check before a worktree is removed.
type liveFreshScan struct{ s *Server }

func (l liveFreshScan) Snapshot(ctx context.Context) (live.Snapshot, error) {
	return l.s.builtin.source.Scan(ctx)
}
