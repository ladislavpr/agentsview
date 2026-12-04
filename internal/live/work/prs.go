package work

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode"
)

const (
	// maxRepos bounds the repos of one session.
	maxRepos = 4
	// maxPRs is a sanity bound on the pull requests of one session.
	maxPRs = 12
)

// baseBranches are never a pull request's head.
var baseBranches = map[string]bool{"main": true, "master": true, "HEAD": true, "develop": true, "development": true}

// baseRefs are where a branch without a pull request is compared to, in
// order: the remote's default branch first.
var baseRefs = []string{"origin/HEAD", "origin/main", "origin/master"}

// lookupBranch reports a branch name worth asking git and gh about: not a
// base branch, and nothing a command line could read as an option or that
// carries spaces or characters unsafeText rejects (branches reported in a
// transcript are whatever a command printed).
func lookupBranch(branch string) bool {
	return branch != "" && !baseBranches[branch] && !strings.HasPrefix(branch, "-") &&
		!strings.ContainsFunc(branch, unicode.IsSpace) && !unsafeText(branch)
}

// commitsWithoutOpenPR returns how many commits of the branch no open pull
// request contains: the ones after the head of its latest PR (not pushed
// to an open PR, or added after a merged or closed one), else the ones not
// on the base branch. Nil when git cannot tell.
func (t *Tracker) commitsWithoutOpenPR(ctx context.Context, path, branch string, pr *branchPR) *int {
	refs := baseRefs
	head := ""
	if pr != nil {
		head = pr.headOID
		refs = []string{pr.headOID}
	}
	key := path + "\x00" + branch + "\x00" + head
	g := t.git
	now := g.now()
	g.mu.Lock()
	c, ok := g.commits[key]
	g.mu.Unlock()
	if ok && c.fresh(now) {
		return c.val
	}
	var count *int
	for _, ref := range refs {
		if ref == "" {
			continue
		}
		if count = g.countCommitsNotIn(ctx, path, branch, ref); count != nil {
			break
		}
	}
	g.mu.Lock()
	g.commits[key] = cached[*int]{val: count, at: now, ttl: shortTTL}
	g.mu.Unlock()
	return count
}

func underDir(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))
}

// workRepos returns the repos the session worked in, most recent first,
// each with the branch it worked on.
func (t *Tracker) workRepos(ctx context.Context, w *transcriptWork, cwdRoot, cwdBranch string) []RepoRef {
	repos := []RepoRef{}
	for _, d := range w.dirs {
		if len(repos) >= maxRepos {
			break
		}
		// Directories are newest first: the first one seen in a repo has
		// the latest work there.
		if slices.ContainsFunc(repos, func(r RepoRef) bool { return underDir(d.dir, r.Path) }) {
			continue
		}
		root := t.git.repoRoot(ctx, d.dir)
		if root == "" || slices.ContainsFunc(repos, func(r RepoRef) bool { return r.Path == root }) {
			continue
		}
		branch := d.branch
		if unsafeText(branch) {
			// What a command printed is not shown or put into a prompt.
			branch = ""
		}
		repos = append(repos, RepoRef{Path: root, Name: filepath.Base(root), Branch: branch})
	}
	// Where the latest work was an edit (not a commit or push that reported
	// its branch, or a reported one unsafe to show), the session works on
	// the branch checked out now.
	for i := range repos {
		if repos[i].Branch != "" {
			continue
		}
		if repos[i].Path == cwdRoot {
			repos[i].Branch = cwdBranch
		} else {
			repos[i].Branch = t.git.branch(ctx, repos[i].Path)
		}
	}
	return repos
}

// sessionPRs is where a session's pull requests stand.
type sessionPRs struct {
	prURLs []string
	// otherRepos are the repos the session works in besides its own
	// directory's.
	otherRepos []RepoRef
	// unpushed are the branches with commits no open PR contains (a PR to
	// open, or commits to push).
	unpushed []RepoRef
}

// resolvePRs finds the session's pull requests, the repos it works in
// besides its own directory's (whose root is cwdRoot), and the branches
// with commits no open PR contains:
//   - the PR of the branch it works on in each repo it changed, then PRs it
//     opened;
//   - a session that changed nothing falls back to its own directory's
//     branch. (When it did change something, that branch may be unrelated
//     work, such as another session's.)
func (t *Tracker) resolvePRs(ctx context.Context, w *transcriptWork, cwd, cwdRoot, cwdBranch string) (sessionPRs, error) {
	var repos []RepoRef
	var created []string
	if w != nil {
		repos = t.workRepos(ctx, w, cwdRoot, cwdBranch)
		created = w.createdPRs
	}
	lookups := repos
	if len(repos) == 0 && len(created) == 0 {
		dir := cwdRoot
		if dir == "" {
			dir = cwd
		}
		lookups = []RepoRef{{Path: dir, Name: filepath.Base(dir), Branch: cwdBranch}}
	}

	type found struct {
		pr       *branchPR
		unpushed bool
	}
	results := make([]found, len(lookups))
	errs := make([]error, len(lookups))
	var wg sync.WaitGroup
	for i, repo := range lookups {
		if !lookupBranch(repo.Branch) {
			continue
		}
		wg.Go(func() {
			pr, err := t.git.branchPR(ctx, repo.Path, repo.Branch)
			if err != nil {
				errs[i] = err
				return
			}
			count := t.commitsWithoutOpenPR(ctx, repo.Path, repo.Branch, pr)
			results[i] = found{pr: pr, unpushed: count != nil && *count > 0}
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return sessionPRs{}, err
	}

	out := sessionPRs{prURLs: []string{}, otherRepos: []RepoRef{}, unpushed: []RepoRef{}}
	add := func(url string) {
		if url != "" && !slices.Contains(out.prURLs, url) && len(out.prURLs) < maxPRs {
			out.prURLs = append(out.prURLs, url)
		}
	}
	for i, r := range results {
		if errs[i] == nil && r.pr != nil {
			add(r.pr.url)
		}
	}
	for _, url := range created {
		add(url)
	}
	for _, r := range repos {
		if r.Path != cwdRoot {
			out.otherRepos = append(out.otherRepos, r)
		}
	}
	for i, r := range results {
		if r.unpushed {
			out.unpushed = append(out.unpushed, lookups[i])
		}
	}
	return out, nil
}
