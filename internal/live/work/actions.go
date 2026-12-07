package work

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.kenn.io/agentsview/internal/live/gitsafe"
)

// ActionKind is a next action a session can be asked to take.
type ActionKind string

const (
	// ActionCommit asks the session to commit the files it edited in a repo.
	ActionCommit ActionKind = "commit"
	// ActionCommitAll asks it to commit every uncommitted change in a repo
	// where it edited none itself, once the user confirmed them: work it
	// did with shell commands or git is not counted as its own. Only where
	// every file is named, and only for the files the user confirmed.
	ActionCommitAll ActionKind = "commit_all"
	// ActionOpenPR asks it to put a branch's commits into a pull request.
	ActionOpenPR ActionKind = "open_pr"
	// ActionFixPR asks it to fix what an open pull request needs.
	ActionFixPR ActionKind = "fix_pr"
	// ActionMergePR asks it to merge a pull request that looks ready.
	ActionMergePR ActionKind = "merge_pr"
)

var (
	// ErrNoAction reports an action the session's work does not offer for
	// the target: nothing to commit there, no such branch or pull request,
	// or nothing to fix or merge.
	ErrNoAction = errors.New("the session's work offers no such action")
	// ErrUnsafePrompt reports a prompt that would carry a control
	// character into the terminal.
	ErrUnsafePrompt = errors.New("the prompt would contain a control character")
	// ErrStaleWork reports a fix_pr or merge_pr on work read too long ago
	// to stand for the pull request's status now.
	ErrStaleWork = errors.New("the session's work was read too long ago to act on its pull requests")
	// ErrChangedFiles reports a commit_all whose confirmed files are no
	// longer the repo's uncommitted changes.
	ErrChangedFiles = errors.New("the uncommitted changes are no longer the ones confirmed")
)

// MaxPRWorkAge is how long ago a session's work may have been read for a
// fix_pr or merge_pr on it: its pull request statuses are themselves up to
// liveTTL old when read.
const MaxPRWorkAge = 2 * liveTTL

// CheckWorkAge returns ErrStaleWork for a fix_pr or merge_pr on work read
// age ago, when that is longer than MaxPRWorkAge.
func CheckWorkAge(kind ActionKind, age time.Duration) error {
	if (kind == ActionFixPR || kind == ActionMergePR) && age > MaxPRWorkAge {
		return ErrStaleWork
	}
	return nil
}

// CanTakePrompt reports whether a session takes a typed prompt: only while
// it runs and is idle at its input. "waiting" means a permission or
// question prompt is on screen, which typed text and its Enter would
// answer instead.
func CanTakePrompt(pid int, status string) bool {
	return pid > 0 && status == "idle"
}

// FixKind is one thing to fix on an open pull request.
type FixKind string

const (
	FixConflicts         FixKind = "conflicts"
	FixBehind            FixKind = "behind"
	FixFailingChecks     FixKind = "failing_checks"
	FixUnresolvedThreads FixKind = "unresolved_threads"
	FixChangesRequested  FixKind = "changes_requested"
)

// FixItem is one thing to fix on an open pull request.
type FixItem struct {
	Kind FixKind `json:"kind" enum:"conflicts,behind,failing_checks,unresolved_threads,changes_requested"`
	// Count is the failing checks or unresolved threads; 0 when unknown.
	Count int `json:"count,omitempty" doc:"Failing checks or unresolved threads, when known"`
	// Blocking marks failing checks and conflicts, which block a merge;
	// the rest only need attention.
	Blocking bool `json:"blocking"`
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// task phrases the fix to follow the pull request in a prompt.
func (f FixItem) task() string {
	switch f.Kind {
	case FixConflicts:
		return "merge its base branch in and resolve the conflicts"
	case FixBehind:
		return "update it from its base branch"
	case FixFailingChecks:
		if f.Count > 0 {
			return "fix the " + plural(f.Count, "failing check")
		}
		return "fix the failing checks"
	case FixUnresolvedThreads:
		return "address the " + plural(f.Count, "unresolved review thread")
	case FixChangesRequested:
		return "address the requested changes"
	}
	return ""
}

// prFixItems lists what an open pull request needs, in the order to do
// them: the base first (it changes what the checks run on), then the
// failing checks, then the review.
func prFixItems(s PRStatus) []FixItem {
	// A push would drop a queued PR from the merge queue, and a stale
	// status may ask for fixes already made.
	if s.State != "OPEN" || s.InMergeQueue || s.StaleFrom != nil {
		return nil
	}
	var items []FixItem
	if s.Mergeable == "CONFLICTING" {
		items = append(items, FixItem{Kind: FixConflicts, Blocking: true})
	} else if s.MergeStateStatus == "BEHIND" {
		items = append(items, FixItem{Kind: FixBehind})
	}
	if s.Checks == "failing" {
		item := FixItem{Kind: FixFailingChecks, Blocking: true}
		if s.ChecksDetail != nil {
			item.Count = s.ChecksDetail.Failing
		}
		items = append(items, item)
	}
	if s.UnresolvedThreads > 0 {
		items = append(items, FixItem{Kind: FixUnresolvedThreads, Count: s.UnresolvedThreads})
	} else if s.ReviewDecision == "CHANGES_REQUESTED" {
		items = append(items, FixItem{Kind: FixChangesRequested})
	}
	return items
}

// isReadyToMerge reports whether a pull request looks ready to merge.
// GitHub's merge state CLEAN (or HAS_HOOKS, the same with merge hooks) only
// says nothing required blocks it: on a branch without protection that
// holds with failing checks or changes requested. So it also needs no
// failing or pending checks, no review asking for changes or still
// required, no unresolved threads, no auto-merge and no place in the merge
// queue, from a status read just now (a stale one may be out of date).
func isReadyToMerge(s PRStatus) bool {
	return s.State == "OPEN" &&
		s.StaleFrom == nil &&
		(s.MergeStateStatus == "CLEAN" || s.MergeStateStatus == "HAS_HOOKS") &&
		s.Checks != "failing" && s.Checks != "pending" &&
		s.ReviewDecision != "CHANGES_REQUESTED" && s.ReviewDecision != "REVIEW_REQUIRED" &&
		s.UnresolvedThreads == 0 &&
		!s.AutoMerge && !s.InMergeQueue && !s.Draft
}

// doneShown is how many merged or closed pull requests a card shows; later
// ones fold into one "+n" chip.
const doneShown = 2

// hideDonePRs marks the pull requests a card folds away: every open one
// shows, and the first merged or closed ones; PRs without a status are
// not counted.
func hideDonePRs(prs []SessionPR) {
	done := 0
	for i := range prs {
		s := prs[i].Status
		if s == nil || s.State == "OPEN" {
			continue
		}
		if done < doneShown {
			done++
			continue
		}
		prs[i].Hidden = true
	}
}

// commitPrompt asks the session to commit the files it edited in a repo,
// naming every one so it never has to guess. Other changes there may be
// another session's work in the same checkout, or files the session's own
// commands generated (a lockfile): it leaves the rest alone.
func commitPrompt(c RepoChanges) string {
	where := c.Path
	if c.Branch != "" {
		where = fmt.Sprintf("%s (branch %s)", c.Path, c.Branch)
	}
	prompt := fmt.Sprintf("Commit your uncommitted changes in %s: %s.", where, strings.Join(c.OwnFiles, ", "))
	if c.OtherFiles > 0 {
		prompt += " Other uncommitted changes there may belong to other sessions: leave them alone," +
			" except files your own commands generated for these changes (such as a lockfile)."
	}
	return prompt
}

// commitAllPrompt asks the session to commit every uncommitted change in a
// repo, which the user confirmed though the session edited none of them
// with its edit tools. It does not type the files' names: anything can
// name a file, and a name typed here would reach the session as the
// user's words. The session reads them from git status instead, run as
// the tracker runs it, and the count ties that list to the one the user
// confirmed.
func commitAllPrompt(c RepoChanges) string {
	where := c.Path
	if c.Branch != "" {
		where = fmt.Sprintf("%s (branch %s)", c.Path, c.Branch)
	}
	entries := "the 1 entry"
	if c.OtherFiles != 1 {
		entries = fmt.Sprintf("the %d entries", c.OtherFiles)
	}
	status := strings.Join(append([]string{"git", "status", "--porcelain"}, gitsafe.StatusArgs...), " ")
	return fmt.Sprintf("Commit all uncommitted changes in %s: %s `%s` lists there."+
		" I checked them: commit them even where you did not make the change yourself."+
		" If it lists a different number, commit nothing and tell me.",
		where, entries, status)
}

// sameFiles reports whether the files the user confirmed are the ones
// listed, in any order.
func sameFiles(confirmed, listed []string) bool {
	if len(confirmed) != len(listed) {
		return false
	}
	a, b := slices.Clone(confirmed), slices.Clone(listed)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// openPRPrompt asks the session to get a branch's commits into a pull
// request: pushed to its open one, or in a new one.
func openPRPrompt(r RepoRef) string {
	return fmt.Sprintf("Branch %s in %s has commits that no open pull request contains:"+
		" push them, and open a pull request for the branch if it has no open one.", r.Branch, r.Path)
}

var whitespaceRun = regexp.MustCompile(`\s+`)

// fixGroup is the fixes chosen for one pull request.
type fixGroup struct {
	url   string
	items []FixItem
}

// Choice is what the user chose for a next action.
type Choice struct {
	// Paths is, for commit_all, the files the user confirmed, as the
	// repo's OtherPaths listed them.
	Paths []string
	// Fixes is, for fix_pr, the fixes to ask for; nil asks for every fix
	// the pull request needs.
	Fixes []FixKind
}

// chosenFixes keeps the fixes whose kind is in chosen, in the order to do
// them; nil chosen keeps them all.
func chosenFixes(fixes []FixItem, chosen []FixKind) []FixItem {
	if chosen == nil {
		return fixes
	}
	var kept []FixItem
	for _, f := range fixes {
		if slices.Contains(chosen, f.Kind) {
			kept = append(kept, f)
		}
	}
	return kept
}

// fixPRPrompt asks for the chosen fixes in one line, grouped by pull
// request.
func fixPRPrompt(groups []fixGroup) string {
	parts := make([]string, len(groups))
	for i, g := range groups {
		tasks := make([]string, len(g.items))
		for j, item := range g.items {
			tasks[j] = item.task()
		}
		parts[i] = fmt.Sprintf("%s: %s.", g.url, strings.Join(tasks, ", then "))
	}
	which := "these pull requests"
	if len(groups) == 1 {
		which = "this pull request"
	}
	return fmt.Sprintf("Please work on %s. %s Push when done.", which, strings.Join(parts, " "))
}

var commitOID = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// mergePRPrompt asks the session to merge a pull request that looked
// ready. The status may be a minute old, so the merge is tied to the head
// commit that was seen (a later push makes it fail), and the session must
// not bypass branch protection when GitHub refuses.
func mergePRPrompt(s PRStatus) string {
	head := ""
	if commitOID.MatchString(s.HeadOID) {
		head = fmt.Sprintf(" only if its head is still %s (gh pr merge --match-head-commit %s)", s.HeadOID, s.HeadOID)
	}
	return fmt.Sprintf("Merge the pull request %s%s: GitHub reported no merge blockers."+
		" Do not bypass branch protection (no --admin); if GitHub refuses, tell me why.", s.URL, head)
}

// Prompt builds the one-line prompt of a next action from the session's
// own work: target is a repo path from w.Changes (commit, commit_all) or w.Unpushed
// (open_pr), or a pull request URL from w.PRs (fix_pr, merge_pr).
// choice holds what the user chose (see Choice); a chosen fix the pull
// request no longer needs is dropped. createPR, when set, replaces the built-in
// open_pr prompt (such as a slash command), collapsed to one line and
// followed by the branch and repo it is for. ErrNoAction reports a target
// the work does not offer the action for, ErrChangedFiles a commit_all
// whose files changed since the user confirmed them.
func Prompt(w SessionWork, kind ActionKind, target string, choice Choice, createPR string) (string, error) {
	prompt := ""
	switch kind {
	case ActionCommit:
		for _, c := range w.Changes {
			if c.Path == target && len(c.OwnFiles) > 0 {
				prompt = commitPrompt(c)
				break
			}
		}
	case ActionCommitAll:
		// Only where the session has no files of its own (there the chip
		// commits those, and leaves the rest alone), and every file is
		// named for the user to confirm.
		for _, c := range w.Changes {
			if c.Path != target || len(c.OwnFiles) > 0 || c.OtherFiles == 0 || len(c.OtherPaths) != c.OtherFiles {
				continue
			}
			if !sameFiles(choice.Paths, c.OtherPaths) {
				return "", ErrChangedFiles
			}
			prompt = commitAllPrompt(c)
			break
		}
	case ActionOpenPR:
		for _, r := range w.Unpushed {
			if r.Path == target {
				prompt = openPRPrompt(r)
				if custom := strings.TrimSpace(whitespaceRun.ReplaceAllString(createPR, " ")); custom != "" {
					// The session may work in several repos: name the one.
					prompt = fmt.Sprintf("%s for branch %s in %s", custom, r.Branch, r.Path)
				}
				break
			}
		}
	case ActionFixPR, ActionMergePR:
		for _, pr := range w.PRs {
			if pr.URL != target || pr.Status == nil {
				continue
			}
			if kind == ActionFixPR {
				if fixes := chosenFixes(pr.Fixes, choice.Fixes); len(fixes) > 0 {
					prompt = fixPRPrompt([]fixGroup{{url: pr.URL, items: fixes}})
				}
			}
			if kind == ActionMergePR && pr.ReadyToMerge {
				prompt = mergePRPrompt(*pr.Status)
			}
			break
		}
	}
	if prompt == "" {
		return "", ErrNoAction
	}
	if unsafeText(prompt) {
		return "", ErrUnsafePrompt
	}
	return prompt, nil
}
