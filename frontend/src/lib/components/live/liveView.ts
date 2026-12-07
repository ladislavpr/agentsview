import type { LivePreview, LiveSession, LiveSessionStatus } from "../../api/generated/index";
import { m } from "../../i18n/index.js";

export const LIVE_STATUSES: readonly LiveSessionStatus[] = [
  "working",
  "waiting",
  "idle",
  "errored",
  "finished",
];

export interface LiveGroup {
  /** The working directory the group's sessions share. */
  key: string;
  project: string;
  sessions: LiveSession[];
}

/** The folder a session runs in: the live page groups and filters by it. */
export function projectKey(session: LiveSession): string {
  return session.cwd || session.project;
}

/** The name the live page shows for a session's folder. */
export function projectLabel(session: LiveSession): string {
  return session.project || projectKey(session);
}

/**
 * Sessions grouped by working directory, as the dashboard shows them: the
 * groups with the most sessions first, then by project name. Sessions keep
 * the server's order (process start) inside a group, so cards do not move
 * when their status changes.
 */
export function groupLiveSessions(sessions: readonly LiveSession[]): LiveGroup[] {
  const groups = new Map<string, LiveGroup>();
  for (const session of sessions) {
    const key = projectKey(session);
    let group = groups.get(key);
    if (!group) {
      group = { key, project: projectLabel(session), sessions: [] };
      groups.set(key, group);
    }
    group.sessions.push(session);
  }
  return [...groups.values()].sort(
    (a, b) =>
      b.sessions.length - a.sessions.length ||
      a.project.localeCompare(b.project) ||
      a.key.localeCompare(b.key),
  );
}

/** The sessions in the order the page draws them: group by group. The
 * number keys and arrows follow this order. */
export function sessionOrder(groups: readonly LiveGroup[]): LiveSession[] {
  return groups.flatMap((group) => group.sessions);
}

export function countByStatus(sessions: readonly LiveSession[]): Record<LiveSessionStatus, number> {
  const counts: Record<LiveSessionStatus, number> = {
    working: 0,
    waiting: 0,
    idle: 0,
    errored: 0,
    finished: 0,
  };
  for (const session of sessions) counts[session.status]++;
  return counts;
}

export interface PreviewLine {
  role: "user" | "assistant";
  text: string;
}

/**
 * Plain text of a short Markdown preview: headings, emphasis, strikethrough,
 * inline code and code fences lose their markers, links and images keep
 * their text. Line breaks stay (the card collapses them). Asterisks and
 * underscores inside words, as in snake_case, are left alone.
 */
export function stripMarkdown(text: string): string {
  return (
    text
      // Code fences: drop the fence lines, keep the code.
      .replace(/^\s*(```|~~~).*$/gm, "")
      .replace(/^\s{0,3}#{1,6}\s+/gm, "")
      .replace(/^\s{0,3}>\s?/gm, "")
      .replace(/!?\[([^\]]*)\]\([^)]*\)/g, "$1")
      .replace(/`([^`]+)`/g, "$1")
      .replace(/(\*\*|__)(?=\S)(.+?)(?<=\S)\1/g, "$2")
      .replace(/~~(?=\S)(.+?)(?<=\S)~~/g, "$1")
      .replace(/(^|[^\w*])\*(?=\S)([^*\n]+?)(?<=\S)\*(?![\w*])/g, "$1$2")
      .replace(/(^|[^\w])_(?=\S)([^_\n]+?)(?<=\S)_(?!\w)/g, "$1$2")
      .trim()
  );
}

/** The branch to show, if any: sessions in a folder that is not a git
 * repository record `HEAD`, which names no branch. */
export function branchLabel(branch: string | undefined | null): string | null {
  const name = branch?.trim();
  return name && name !== "HEAD" ? name : null;
}

/** The newer of the last user message and the last assistant text, as
 * plain text. */
export function previewLine(preview: LivePreview): PreviewLine | null {
  const assistant = stripMarkdown(preview.last_assistant_text ?? "");
  const user = stripMarkdown(preview.last_user_message ?? "");
  if (preview.assistant_is_newer && assistant) return { role: "assistant", text: assistant };
  if (user) return { role: "user", text: user };
  if (assistant) return { role: "assistant", text: assistant };
  return null;
}

/** Tools whose prompt asks the user to pick an answer rather than allow a
 * call: Return would pick whichever option is highlighted and Escape would
 * dismiss the question, so Approve and Reject do not fit them. */
const QUESTION_TOOLS = new Set(["AskUserQuestion", "ExitPlanMode"]);

/** What a waiting session waits for: a tool approval, an answer to a
 * question it asked with a tool, or a reply at its prompt. */
export type LiveWaiting = "approval" | "question" | "reply";

export function waitingFor(
  session: Pick<LiveSession, "status" | "pending_tool_use" | "preview">,
): LiveWaiting | null {
  if (session.status !== "waiting") return null;
  if (!session.pending_tool_use) return "reply";
  return session.preview.last_tools.some((tool) => QUESTION_TOOLS.has(tool.name))
    ? "question"
    : "approval";
}

export function awaitingLabel(waiting: LiveWaiting): string {
  switch (waiting) {
    case "approval":
      return m.live_awaiting_approval();
    case "question":
      return m.live_awaiting_question();
    case "reply":
      return m.live_awaiting_reply();
  }
}

/** Sessions without a Claude session id yet are listed as `pid-<pid>`;
 * they have no transcript to open. */
export function hasTranscript(session: Pick<LiveSession, "id">): boolean {
  return !session.id.startsWith("pid-");
}

export function liveStatusLabel(status: LiveSessionStatus): string {
  switch (status) {
    case "working":
      return m.live_status_working();
    case "waiting":
      return m.live_status_waiting();
    case "idle":
      return m.live_status_idle();
    case "errored":
      return m.live_status_errored();
    case "finished":
      return m.live_status_finished();
  }
}

/** The status dot's label for a session that runs now, in place of the
 * archive's recency guess: "Running · waiting for approval". */
export function liveDotLabel(session: LiveSession): string {
  switch (session.status) {
    case "working":
      return m.live_dot_working();
    case "waiting":
      switch (waitingFor(session)) {
        case "approval":
          return m.live_dot_approval();
        case "question":
          return m.live_dot_question();
        default:
          return m.live_dot_reply();
      }
    case "idle":
      return m.live_dot_idle();
    case "errored":
      return m.live_dot_errored();
    case "finished":
      return m.live_dot_finished();
  }
}

export function liveStatusCountLabel(status: LiveSessionStatus, count: number): string {
  switch (status) {
    case "working":
      return m.live_count_working({ count });
    case "waiting":
      return m.live_count_waiting({ count });
    case "idle":
      return m.live_count_idle({ count });
    case "errored":
      return m.live_count_errored({ count });
    case "finished":
      return m.live_count_finished({ count });
  }
}

export function sessionTitle(session: LiveSession): string {
  return session.title?.trim() || m.live_untitled();
}

/** The terminal app the session runs in; the app's own terminals by a
 * localized name. */
export function terminalAppName(session: LiveSession): string {
  return session.terminal.app === "builtin" ? m.live_terminal_builtin() : session.terminal.app_name;
}

/** Where the session shows: the terminal app, plus its tmux pane. */
export function terminalLabel(session: LiveSession): string {
  const app = terminalAppName(session);
  const { tmux } = session.terminal;
  if (!tmux) return app;
  return `${app} · tmux ${tmux.session}:${tmux.window}.${tmux.pane}`;
}

export type LiveViewMode = "grid" | "list";

const VIEW_MODE_KEY = "agentsview-live-view-mode";
const HIDE_STALE_KEY = "agentsview-live-hide-stale";

function storage(): Storage | null {
  return typeof localStorage === "undefined" ? null : localStorage;
}

export function loadViewMode(): LiveViewMode {
  return storage()?.getItem(VIEW_MODE_KEY) === "list" ? "list" : "grid";
}

export function saveViewMode(mode: LiveViewMode): void {
  storage()?.setItem(VIEW_MODE_KEY, mode);
}

export function loadHideStale(): boolean {
  return storage()?.getItem(HIDE_STALE_KEY) === "1";
}

export function saveHideStale(hide: boolean): void {
  if (hide) storage()?.setItem(HIDE_STALE_KEY, "1");
  else storage()?.removeItem(HIDE_STALE_KEY);
}

/** The name of a place new sessions can open in. iTerm2 and tmux are
 * product names; Terminal is the macOS app's localized name. */
export function terminalChoiceLabel(choice: "builtin" | "iterm" | "terminal-app" | "tmux"): string {
  switch (choice) {
    case "builtin":
      return m.live_terminal_builtin();
    case "iterm":
      return "iTerm2";
    case "terminal-app":
      return m.live_terminal_option_terminal_app();
    case "tmux":
      return "tmux";
  }
}

/** The last part of a folder path: "shop" for "/work/shop/". */
export function folderName(path: string): string {
  const parts = path.split(/[\\/]+/).filter(Boolean);
  return parts.at(-1) ?? path;
}
