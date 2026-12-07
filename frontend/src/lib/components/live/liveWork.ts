import type {
  LiveNextActionRequest,
  LiveSession,
  LiveworkFixItem,
  LiveworkPRStatus,
  LiveworkRepoChanges,
  LiveworkSessionPR,
} from "../../api/generated/index";
import { formatDateTime, m } from "../../i18n/index.js";
import { formatCount } from "../../utils/format.js";

/**
 * Agent Session Control: what a live session works on (its repos, branch,
 * uncommitted changes and pull requests, from the snapshot's `work`) put
 * into words and states for the Live cards and the session header.
 */

/** How long a Merge button waits for the confirming click. */
export const MERGE_CONFIRM_MS = 4000;
/** A confirming click this soon after arming is the second half of a
 * double click, not a decision. */
export const MERGE_MIN_CONFIRM_MS = 500;

/** Files named in a tooltip; the rest are counted. */
export const TIP_FILES = 5;

/** A session takes a typed prompt only while it runs and is idle at its
 * input: "waiting" means a permission or question prompt is on screen,
 * which the prompt and its Enter would answer instead. The server checks
 * the same before it types. */
export function canTakePrompt(session: Pick<LiveSession, "pid" | "status">): boolean {
  return session.pid > 0 && session.status === "idle";
}

/** The id of the note LiveNextActions shows while the session cannot take
 * a prompt; the next-action buttons, wherever they sit, point at it. */
export function nextReasonId(sessionId: string): string {
  return `live-next-reason-${sessionId}`;
}

/** The last segment of a path. */
export function baseName(path: string): string {
  const parts = path.split(/[/\\]/).filter(Boolean);
  return parts.at(-1) ?? path;
}

export interface WorkPlace {
  /** The repository's name: its main checkout's for a linked worktree. */
  repo: string;
  /** Where the session works: the worktree or the checkout. */
  path: string;
  branch: string | null;
  /** The main checkout, when the session works in a linked worktree. */
  worktreeOf: string | null;
}

/** The repository and branch the session works in, or null before its
 * work was read (or outside any repository). */
export function workPlace(session: LiveSession): WorkPlace | null {
  const work = session.work;
  if (!work?.root) return null;
  const branch = work.branch?.trim();
  return {
    repo: baseName(work.main_worktree || work.root),
    path: work.root,
    branch: branch && branch !== "HEAD" ? branch : null,
    worktreeOf: work.main_worktree || null,
  };
}

/** The uncommitted changes of the repo at `path`, if any. */
export function changesAt(session: LiveSession, path: string): LiveworkRepoChanges | undefined {
  return session.work?.changes.find((c) => c.path === path);
}

/** The work a clean-up of the session's worktree would lose. */
export interface WorkAtRisk {
  /** Uncommitted files in the worktree. */
  uncommitted: number;
  /** Branches there with commits no open pull request contains. */
  unpushed: string[];
  /** Commits on no remote and no branch that stays, as the server
   * counted them when it refused the clean-up. */
  unpushedCommits?: number;
}

/** What cleaning up the session's worktree would lose, as the snapshot
 * shows it, or null when it shows nothing to lose. */
export function cleanupRisk(session: LiveSession): WorkAtRisk | null {
  const place = workPlace(session);
  if (!place) return null;
  const changes = changesAt(session, place.path);
  const uncommitted = changes ? changedFileCount(changes) : 0;
  const unpushed: string[] = [];
  for (const ref of session.work?.unpushed ?? []) {
    const branch = ref.branch || place.branch || ref.name;
    if (ref.path === place.path && !unpushed.includes(branch)) unpushed.push(branch);
  }
  return uncommitted > 0 || unpushed.length > 0 ? { uncommitted, unpushed } : null;
}

/** Changes in a repo the card shows no chip for otherwise: neither the
 * session's own repo nor one of the other repos it changed. */
export function looseChanges(session: LiveSession): LiveworkRepoChanges[] {
  const work = session.work;
  if (!work) return [];
  const shown = new Set([work.root, ...work.repos.map((r) => r.path)]);
  return work.changes.filter((c) => !shown.has(c.path));
}

function fileList(files: readonly string[]): string {
  const shown = files.slice(0, TIP_FILES).join(", ");
  const rest = files.length - TIP_FILES;
  return rest > 0 ? m.live_work_files_more({ files: shown, countLabel: formatCount(rest) }) : shown;
}

/** How many files a changes chip counts. */
export function changedFileCount(changes: LiveworkRepoChanges): number {
  return changes.own_files.length + changes.other_files;
}

/** What a click on a changes chip does: ask the session to commit, wait
 * until it is idle, or nothing (a chip that only shows the changes). */
export type CommitHint = "click" | "idle" | "none";

/** What a repo's uncommitted changes are and what a click on their chip
 * does: the files the session edited (up to TIP_FILES named), whether it
 * can be asked to commit them now, and how many other files changed. */
export function changesTip(changes: LiveworkRepoChanges, commit: CommitHint): string {
  const parts: string[] = [];
  const own = changes.own_files.length;
  if (own > 0) {
    parts.push(
      m.live_work_changes_own({
        count: own,
        countLabel: formatCount(own),
        files: fileList(changes.own_files),
      }),
    );
    if (commit === "click") parts.push(m.live_work_changes_commit_click());
    if (commit === "idle") parts.push(m.live_work_changes_commit_idle());
  }
  if (changes.other_files > 0) {
    parts.push(
      m.live_work_changes_other({
        count: changes.other_files,
        countLabel: formatCount(changes.other_files),
      }),
    );
    // With no files of its own, the click commits these after a review.
    if (own === 0 && commit === "click") parts.push(m.live_work_changes_commit_all_click());
    if (own === 0 && commit === "idle") parts.push(m.live_work_changes_commit_idle());
  }
  return parts.join(" · ");
}

/** The look of a pull request badge: its overall tone and what it shows. */
export type PrTone =
  | "merged"
  | "closed"
  | "failing"
  | "pending"
  | "attention"
  | "passing"
  | "neutral";

export interface PrBadgeState {
  tone: PrTone;
  /** The status is out of date: GitHub could not be read since. */
  stale: boolean;
  draft: boolean;
  /** "queued" in the merge queue, "auto" with auto-merge on. */
  queue: "queued" | "auto" | null;
  /** Passing of total checks, when the checks are known. */
  checks: { state: "passing" | "failing" | "pending"; passing: number; total: number } | null;
  unresolved: number;
  review: "approved" | "changes_requested" | null;
  behind: boolean;
  conflicts: boolean;
}

export function prTone(status: LiveworkPRStatus): PrTone {
  if (status.state === "MERGED") return "merged";
  if (status.state === "CLOSED") return "closed";
  if (status.checks === "failing" || status.mergeable === "CONFLICTING") return "failing";
  if (status.checks === "pending") return "pending";
  if (
    status.unresolved_threads > 0 ||
    status.merge_state_status === "BEHIND" ||
    status.merge_state_status === "BLOCKED" ||
    status.review_decision === "CHANGES_REQUESTED"
  ) {
    return "attention";
  }
  if (status.checks === "passing") return "passing";
  return "neutral";
}

export function prBadgeState(status: LiveworkPRStatus): PrBadgeState {
  const open = status.state === "OPEN";
  const detail = status.checks_detail;
  return {
    tone: prTone(status),
    stale: !!status.stale_from,
    draft: open && status.draft,
    queue: !open ? null : status.in_merge_queue ? "queued" : status.auto_merge ? "auto" : null,
    checks:
      open && detail && status.checks !== "none"
        ? { state: status.checks, passing: detail.passing, total: detail.total }
        : null,
    unresolved: open ? status.unresolved_threads : 0,
    review: !open
      ? null
      : status.review_decision === "APPROVED"
        ? "approved"
        : status.review_decision === "CHANGES_REQUESTED"
          ? "changes_requested"
          : null,
    behind: open && status.merge_state_status === "BEHIND",
    conflicts: open && status.mergeable === "CONFLICTING",
  };
}

function shortTime(iso: string): string {
  return formatDateTime(new Date(iso), { hour: "2-digit", minute: "2-digit" });
}

/** The badge's tooltip: the state in words, after how old it is when
 * GitHub could not be read since. */
export function prTip(status: LiveworkPRStatus | undefined): string {
  if (!status) return m.live_pr_tip_unknown();
  const text = prStatusText(status);
  return status.stale_from
    ? m.live_pr_tip_stale({ time: shortTime(status.stale_from), status: text })
    : text;
}

function prStatusText(status: LiveworkPRStatus): string {
  if (status.state === "MERGED") return m.live_pr_tip_merged();
  if (status.state === "CLOSED") return m.live_pr_tip_closed();
  const parts: string[] = [];
  if (status.draft) parts.push(m.live_pr_tip_draft());
  if (status.in_merge_queue) parts.push(m.live_pr_tip_queued());
  else if (status.auto_merge) parts.push(m.live_pr_tip_auto_merge());
  const d = status.checks_detail;
  if (d) {
    if (status.checks === "passing") {
      parts.push(
        m.live_pr_tip_checks_passing({ count: d.total, countLabel: formatCount(d.total) }),
      );
    } else if (status.checks === "failing") {
      parts.push(
        m.live_pr_tip_checks_failing({
          failing: formatCount(d.failing),
          passing: formatCount(d.passing),
        }),
      );
    } else if (status.checks === "pending") {
      parts.push(
        m.live_pr_tip_checks_pending({
          pending: formatCount(d.pending),
          passing: formatCount(d.passing),
        }),
      );
    }
  }
  if (status.review_decision === "APPROVED") parts.push(m.live_pr_tip_approved());
  else if (status.review_decision === "CHANGES_REQUESTED")
    parts.push(m.live_pr_tip_changes_requested());
  else if (status.review_decision === "REVIEW_REQUIRED")
    parts.push(m.live_pr_tip_review_required());
  if (status.unresolved_threads > 0) {
    parts.push(
      m.live_pr_tip_unresolved({
        count: status.unresolved_threads,
        countLabel: formatCount(status.unresolved_threads),
      }),
    );
  }
  if (status.merge_state_status === "BEHIND") parts.push(m.live_pr_tip_behind());
  if (status.mergeable === "CONFLICTING") parts.push(m.live_pr_tip_conflicts());
  if (status.merge_state_status === "BLOCKED") parts.push(m.live_pr_tip_blocked());
  return parts.join(" · ") || m.live_pr_tip_open();
}

/** The pull requests a card shows, and the merged or closed ones it folds
 * into one "+n" chip (the server marks those `hidden`). */
export function splitPrs(prs: readonly LiveworkSessionPR[]): {
  shown: LiveworkSessionPR[];
  hidden: LiveworkSessionPR[];
} {
  return {
    shown: prs.filter((pr) => !pr.hidden),
    hidden: prs.filter((pr) => pr.hidden),
  };
}

/** The folded chip's text: "+2 merged" when every folded one merged. */
export function hiddenPrsLabel(hidden: readonly LiveworkSessionPR[]): string {
  const countLabel = formatCount(hidden.length);
  return hidden.every((pr) => pr.status?.state === "MERGED")
    ? m.live_pr_more_merged({ countLabel })
    : m.live_pr_more({ countLabel });
}

export function hiddenPrsTip(hidden: readonly LiveworkSessionPR[]): string {
  const list = hidden
    .map((pr) =>
      pr.status?.state === "MERGED"
        ? m.live_pr_hidden_merged({ label: pr.label })
        : m.live_pr_hidden_closed({ label: pr.label }),
    )
    .join(" · ");
  return m.live_pr_more_title({ list });
}

/** One fix of a pull request in words, to follow the pull request's name. */
export function fixText(fix: LiveworkFixItem): string {
  const count = fix.count ?? 0;
  switch (fix.kind) {
    case "conflicts":
      return m.live_fix_conflicts();
    case "behind":
      return m.live_fix_behind();
    case "failing_checks":
      return count > 0
        ? m.live_fix_failing_checks({ count, countLabel: formatCount(count) })
        : m.live_fix_failing_checks_unknown();
    case "unresolved_threads":
      return m.live_fix_unresolved_threads({ count, countLabel: formatCount(count) });
    case "changes_requested":
      return m.live_fix_changes_requested();
  }
}

/** The pull requests with something to fix, each with whether a fix
 * blocks its merge (failing checks, conflicts) or only needs attention. */
export function prsToFix(
  prs: readonly LiveworkSessionPR[],
): { pr: LiveworkSessionPR; blocking: boolean }[] {
  return prs
    .filter((pr) => pr.fixes.length > 0)
    .map((pr) => ({ pr, blocking: pr.fixes.some((fix) => fix.blocking) }));
}

/** The pull requests that look ready to merge. */
export function readyToMerge(prs: readonly LiveworkSessionPR[]): LiveworkSessionPR[] {
  return prs.filter((pr) => pr.ready_to_merge);
}

/** What the user chose for a next action: for commit_all the files they
 * confirmed, for fix_pr the fixes they checked. */
export type NextActionChoice = Pick<LiveNextActionRequest, "paths" | "fixes">;

/** The request body of a next action: the server builds the prompt from
 * the session's own work, so only the kind and its target travel, and what
 * the user chose. */
export function nextActionBody(
  kind: LiveNextActionRequest["kind"],
  target: string,
  choice: NextActionChoice = {},
): LiveNextActionRequest {
  return { kind, target, ...choice };
}
