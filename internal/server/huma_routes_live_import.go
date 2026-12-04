package server

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"

	"github.com/danielgtaylor/huma/v2"

	"go.kenn.io/agentsview/internal/live/legacy"
	"go.kenn.io/agentsview/internal/live/livecfg"
)

// legacyAppDirName is the earlier app's folder in the home folder.
const legacyAppDirName = ".agent-session-control"

// defaultLiveLegacyDir is the earlier app's folder, or "" when the home
// folder is unknown.
func defaultLiveLegacyDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, legacyAppDirName)
}

// registerLiveImportRoutes registers the one-time import of the earlier
// app's settings. Its files name folders of this machine: callers on this
// machine only.
func (s *Server) registerLiveImportRoutes(group *huma.Group) {
	local, timeout := s.liveLocalOnly, s.humaTimeout()
	registerRoute(group, http.MethodGet, "/import-legacy", "Tell what importing the earlier app's settings would do", s.humaLiveImportPreview, timeout, local)
	registerRoute(group, http.MethodPost, "/import-legacy", "Import the earlier app's settings", s.humaLiveImport, timeout, local)
}

type liveImported struct {
	Settings []string `json:"settings" doc:"Keys of the Live settings the import sets: repo_roots, default_terminal, create_pr_prompt, ask_before_agent_resume"`
	Titles   int      `json:"titles" doc:"Sessions whose title and description overrides the import adds"`
}

type liveImportResponse struct {
	Available    bool                `json:"available" doc:"The earlier app's config.json or session-meta.json exists"`
	Imported     liveImported        `json:"imported" doc:"What the import sets: on GET what it would set, on POST what it set"`
	Skipped      []legacy.Skip       `json:"skipped" doc:"What the import leaves out, and why"`
	BrowserPrefs legacy.BrowserPrefs `json:"browser_prefs" doc:"The earlier app's settings that the UI keeps in the browser, for it to store"`
}

// liveImportSources checks that an import can run and reads the earlier
// app's files. It answers 503 outside a local daemon, without a data
// folder, or without a home folder.
func (s *Server) liveImportSources(ctx context.Context) (legacy.Files, error) {
	if err := s.requireLiveSessions(ctx); err != nil {
		return legacy.Files{}, err
	}
	if s.liveDataDir() == "" || s.liveLifecycle.meta == nil || s.liveLegacyDir == "" {
		return legacy.Files{}, apiError(http.StatusServiceUnavailable, "the server has no data folder to import settings into")
	}
	return legacy.Read(s.liveLegacyDir), nil
}

// humaLiveImportPreview tells what POST would import now; it writes
// nothing.
func (s *Server) humaLiveImportPreview(ctx context.Context, _ *emptyInput) (*jsonOutput[liveImportResponse], error) {
	files, err := s.liveImportSources(ctx)
	if err != nil {
		return nil, err
	}
	current, table, err := livecfg.Read(livecfg.Path(s.liveDataDir()))
	if err != nil {
		return nil, apiError(http.StatusConflict, "the [live] table of config.toml cannot be read; fix or remove it first")
	}
	plan := files.Plan(current, table)
	return s.liveImportResult(ctx, files, plan, false)
}

// humaLiveImport imports the earlier app's settings into the Live
// settings, where the [live] table does not set its own, and its title
// overrides into live-meta.json, where a session has none. It only reads
// the earlier app's files.
func (s *Server) humaLiveImport(ctx context.Context, _ *emptyInput) (*jsonOutput[liveImportResponse], error) {
	files, err := s.liveImportSources(ctx)
	if err != nil {
		return nil, err
	}
	// An unreadable live-meta.json refuses the import before anything is
	// written.
	if _, err := s.liveLifecycle.meta.Import(ctx, nil, false); err != nil {
		return nil, liveLifecycleError("import overrides", err)
	}
	var plan legacy.Plan
	_, err = s.updateLiveSettings(func(current livecfg.Settings, table map[string]any) (livecfg.Settings, error) {
		plan = files.Plan(current, table)
		if len(plan.Changed) == 0 {
			return current, errNothingToSave
		}
		return plan.Settings, nil
	})
	if err != nil && !errors.Is(err, errNothingToSave) {
		return nil, err
	}
	return s.liveImportResult(ctx, files, plan, true)
}

// errNothingToSave ends updateLiveSettings without writing.
var errNothingToSave = errors.New("nothing to save")

// liveImportResult adds the title overrides to plan, or counts them
// without write, and answers what the import does.
func (s *Server) liveImportResult(
	ctx context.Context, files legacy.Files, plan legacy.Plan, write bool,
) (*jsonOutput[liveImportResponse], error) {
	titles, err := s.liveLifecycle.meta.Import(ctx, plan.Meta, write)
	if err != nil {
		return nil, liveLifecycleError("import overrides", err)
	}
	plan.MetaSkipped(titles)
	settings := plan.Changed
	if settings == nil {
		settings = []string{}
	}
	skipped := plan.Skipped
	if skipped == nil {
		skipped = []legacy.Skip{}
	}
	return &jsonOutput[liveImportResponse]{Body: liveImportResponse{
		Available:    files.Found,
		Imported:     liveImported{Settings: settings, Titles: titles.Added},
		Skipped:      skipped,
		BrowserPrefs: plan.Browser,
	}}, nil
}
