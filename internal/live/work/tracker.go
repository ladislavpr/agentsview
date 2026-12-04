package work

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// refreshInterval is how often a session's work is computed again when
// its transcript did not change.
const refreshInterval = 15 * time.Second

// maxRealDirs bounds the cache of resolved directories.
const maxRealDirs = 1024

// maxProcesses bounds the git processes, and separately the gh processes,
// a Tracker runs at once: one poll asks about every session in parallel.
const maxProcesses = 4

// limited returns run allowing at most n calls at a time; a call waiting
// for its turn fails when ctx ends.
func limited(run Runner, n int) Runner {
	slots := make(chan struct{}, n)
	return func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		defer func() { <-slots }()
		return run(ctx, dir, args...)
	}
}

// Session is what the Tracker needs to know about a live session.
type Session struct {
	ID string
	// Cwd is the working directory of the session's process.
	Cwd string
	// Branch is the git branch the transcript recorded, used when the
	// working directory's branch cannot be read.
	Branch string
	// TranscriptPath is the session's JSONL transcript; empty when it has
	// none yet.
	TranscriptPath string
}

// RepoRef is a repo a session works in.
type RepoRef struct {
	Path   string `json:"path" doc:"Root directory of the repo or worktree"`
	Name   string `json:"name"`
	Branch string `json:"branch,omitempty" doc:"Branch the session works on there"`
}

// RepoChanges is the uncommitted changes in a repo a session works in.
type RepoChanges struct {
	Path       string   `json:"path" doc:"Root directory of the repo or worktree"`
	Name       string   `json:"name"`
	Branch     string   `json:"branch,omitempty"`
	OwnFiles   []string `json:"own_files" doc:"Changed files the session edited itself, relative to the repo root"`
	OtherFiles int      `json:"other_files" doc:"How many other files have uncommitted changes"`
	// OtherPaths names the other files for the user to confirm a
	// commit_all; names unsafe to show or type are left out.
	OtherPaths []string `json:"other_paths" doc:"Up to 20 of the other changed files, relative to the repo root (an untracked directory ends in a slash)"`
}

// SessionPR is a pull request of a session's work.
type SessionPR struct {
	URL   string `json:"url"`
	Label string `json:"label" doc:"repo#number"`
	// Status is nil until GitHub was read (or when gh is missing or logged
	// out).
	Status       *PRStatus `json:"status,omitempty"`
	ReadyToMerge bool      `json:"ready_to_merge" doc:"Open with no merge blockers, failing or pending checks, or open review"`
	Fixes        []FixItem `json:"fixes" doc:"What the open pull request needs, in the order to do it"`
	Hidden       bool      `json:"hidden" doc:"A merged or closed pull request a card folds into its +n chip"`
}

// SessionWork is what a live session works on.
type SessionWork struct {
	Root         string        `json:"root,omitempty" doc:"Root of the repo holding the session's working directory"`
	Branch       string        `json:"branch,omitempty" doc:"Branch checked out in the session's working directory"`
	MainWorktree string        `json:"main_worktree,omitempty" doc:"Main checkout, when the working directory is in a linked worktree"`
	Repos        []RepoRef     `json:"repos" doc:"Other repos the session changed, most recent first"`
	Changes      []RepoChanges `json:"changes" doc:"Repos the session works in with uncommitted changes, its own directory's first"`
	PRs          []SessionPR   `json:"prs" doc:"Pull requests of the session's work, most relevant first"`
	Unpushed     []RepoRef     `json:"unpushed" doc:"Branches with commits no open pull request contains"`
}

// Config configures a Tracker.
type Config struct {
	// Git and GH run git and gh; when nil, the executables found in the
	// Homebrew directories, then on PATH.
	Git, GH Runner
	// Home is the folder "~" means in a transcript's `cd`;
	// os.UserHomeDir when empty.
	Home string
	// Now returns the current time; time.Now when nil.
	Now func() time.Time
}

// Tracker computes what live sessions work on. It keeps each transcript's
// scan between calls (forgotten by Prune) and caches git and GitHub
// answers briefly. A Tracker is safe for concurrent use.
type Tracker struct {
	git         *gitInfo
	transcripts *transcripts
	prs         *prCache
	now         func() time.Time

	mu       sync.Mutex
	realDirs map[string]string
	results  map[string]sessionResult
}

// sessionResult is a session's work as last computed, without PR
// statuses (attached on every call).
type sessionResult struct {
	work  SessionWork
	at    time.Time
	input Session
	size  int64
	mtime time.Time
}

// NewTracker returns a Tracker.
func NewTracker(cfg Config) *Tracker {
	if cfg.Git == nil {
		cfg.Git = execRunner(findBinary("git"), "GIT_TERMINAL_PROMPT=0")
	}
	if cfg.GH == nil {
		cfg.GH = execRunner(findBinary("gh"), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1")
	}
	if cfg.Home == "" {
		cfg.Home, _ = os.UserHomeDir()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	gh := limited(cfg.GH, maxProcesses)
	git := newGitInfo(limited(cfg.Git, maxProcesses), gh, cfg.Now)
	return &Tracker{
		git:         git,
		transcripts: newTranscripts(cfg.Home),
		prs: newPRCache(func(ctx context.Context, urls []string) prRead {
			return readPRStatuses(ctx, gh, urls)
		}, cfg.Now, git.pause),
		now:      cfg.Now,
		realDirs: map[string]string{},
		results:  map[string]sessionResult{},
	}
}

// Work returns what each session works on, in the order given. A session's
// repos, changes and branches are computed again when its transcript or
// directory changed, or every refreshInterval; its pull requests' statuses
// come from the status cache on every call, which reads GitHub (one query
// per 25 PRs, for all the sessions together) only for the ones out of date.
//
// Work runs git and gh, each call bounded by a timeout, and may wait for a
// GitHub read: call it off any latency-sensitive path. Only a canceled ctx
// fails it; git or gh failing leaves the affected parts empty.
func (t *Tracker) Work(ctx context.Context, sessions []Session) ([]SessionWork, error) {
	works := make([]SessionWork, len(sessions))
	errs := make([]error, len(sessions))
	var wg sync.WaitGroup
	for i, s := range sessions {
		wg.Go(func() { works[i], errs[i] = t.sessionWork(ctx, s) })
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}

	var urls []string
	for _, w := range works {
		for _, pr := range w.PRs {
			if _, ok := parsePRURL(pr.URL); ok && !slices.Contains(urls, pr.URL) {
				urls = append(urls, pr.URL)
			}
		}
	}
	statuses := map[string]*PRStatus{}
	if len(urls) > 0 {
		var err error
		if statuses, err = t.prs.get(ctx, urls); err != nil {
			return nil, err
		}
	}
	for i := range works {
		prs := make([]SessionPR, len(works[i].PRs))
		for j, pr := range works[i].PRs {
			pr.Status, pr.Fixes, pr.ReadyToMerge = statuses[pr.URL], []FixItem{}, false
			if pr.Status != nil {
				pr.Fixes = append(pr.Fixes, prFixItems(*pr.Status)...)
				pr.ReadyToMerge = isReadyToMerge(*pr.Status)
			}
			prs[j] = pr
		}
		hideDonePRs(prs)
		works[i].PRs = prs
	}
	return works, nil
}

// sessionWork returns the session's work as last computed, computing it
// again when due.
func (t *Tracker) sessionWork(ctx context.Context, s Session) (SessionWork, error) {
	var size int64
	var mtime time.Time
	if s.TranscriptPath != "" {
		if info, err := os.Stat(s.TranscriptPath); err == nil {
			size, mtime = info.Size(), info.ModTime()
		}
	}
	now := t.now()
	t.mu.Lock()
	prev, ok := t.results[s.ID]
	t.mu.Unlock()
	if ok && prev.input == s && prev.size == size && prev.mtime.Equal(mtime) && now.Sub(prev.at) < refreshInterval {
		return prev.work, nil
	}
	w, err := t.compute(ctx, s)
	if err != nil {
		return SessionWork{}, err
	}
	t.mu.Lock()
	t.results[s.ID] = sessionResult{work: w, at: now, input: s, size: size, mtime: mtime}
	t.mu.Unlock()
	return w, nil
}

func (t *Tracker) compute(ctx context.Context, s Session) (SessionWork, error) {
	var tw *transcriptWork
	if s.TranscriptPath != "" {
		read, err := t.transcripts.read(ctx, s.TranscriptPath, s.Cwd)
		if err == nil {
			tw = &read
		} else if ctx.Err() != nil {
			return SessionWork{}, ctx.Err()
		}
	}
	root := t.git.repoRoot(ctx, s.Cwd)
	branch := s.Branch
	if root != "" {
		if b := t.git.branch(ctx, root); b != "" {
			branch = b
		}
	}
	prs, err := t.resolvePRs(ctx, tw, s.Cwd, root, branch)
	if err != nil {
		return SessionWork{}, err
	}
	var repos []RepoRef
	if root != "" {
		repos = append(repos, RepoRef{Path: root, Name: filepath.Base(root), Branch: branch})
	}
	repos = append(repos, prs.otherRepos...)
	var edited []editedFile
	if tw != nil {
		edited = tw.editedFiles
	}
	changes, err := t.uncommitted(ctx, repos, edited)
	if err != nil {
		return SessionWork{}, err
	}
	w := SessionWork{
		Root:     root,
		Branch:   branch,
		Repos:    prs.otherRepos,
		Changes:  changes,
		PRs:      make([]SessionPR, len(prs.prURLs)),
		Unpushed: prs.unpushed,
	}
	if root != "" {
		if main := t.git.mainWorktree(ctx, root); main != "" && main != root {
			w.MainWorktree = main
		}
	}
	for i, url := range prs.prURLs {
		w.PRs[i] = SessionPR{URL: url, Label: prLabel(url)}
	}
	return w, ctx.Err()
}

// Prune forgets what no live session uses any more: the transcripts (and
// subagent transcripts) and work of sessions not in live, and git answers
// past their time.
func (t *Tracker) Prune(live []Session) {
	paths := make([]string, 0, len(live))
	ids := map[string]bool{}
	for _, s := range live {
		ids[s.ID] = true
		if s.TranscriptPath != "" {
			paths = append(paths, s.TranscriptPath)
		}
	}
	t.transcripts.prune(paths)
	t.git.dropExpired()
	t.mu.Lock()
	defer t.mu.Unlock()
	for id := range t.results {
		if !ids[id] {
			delete(t.results, id)
		}
	}
	if len(t.realDirs) > maxRealDirs {
		clear(t.realDirs)
	}
}
