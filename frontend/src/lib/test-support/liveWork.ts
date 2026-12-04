import type {
  LiveSession,
  LiveworkPRStatus,
  LiveworkSessionPR,
  LiveworkSessionWork,
} from "../api/generated/index";

/** A running Claude Code session, idle at its prompt, in /work/shop on
 * feat/cart. */
export function liveSession(overrides: Partial<LiveSession> = {}): LiveSession {
  return {
    id: "0b6c3a52-1111-4222-8333-944455556666",
    pid: 4242,
    cwd: "/work/shop",
    project: "shop",
    branch: "feat/cart",
    status: "idle",
    status_from_registry: true,
    title: "Add the cart page",
    last_activity: "2026-05-01T10:00:00Z",
    preview: {
      assistant_is_newer: true,
      last_user_message: "add a cart page",
      last_assistant_text: "The cart page renders the items.",
      last_tools: [],
      message_count: 6,
    },
    pending_tool_use: false,
    stale: false,
    orphaned: false,
    terminal: { app: "ghostty", app_name: "Ghostty" },
    ...overrides,
  };
}

/** The session's work: the shop checkout on feat/cart, nothing else. */
export function work(overrides: Partial<LiveworkSessionWork> = {}): LiveworkSessionWork {
  return {
    root: "/work/shop",
    branch: "feat/cart",
    changes: [],
    prs: [],
    repos: [],
    unpushed: [],
    ...overrides,
  };
}

/** An open pull request with passing checks and nothing to do. */
export function prStatus(overrides: Partial<LiveworkPRStatus> = {}): LiveworkPRStatus {
  return {
    url: "https://github.com/acme/shop/pull/7",
    state: "OPEN",
    draft: false,
    auto_merge: false,
    in_merge_queue: false,
    checks: "passing",
    checks_detail: { passing: 4, failing: 0, pending: 0, total: 4 },
    comment_count: 0,
    merge_state_status: "CLEAN",
    mergeable: "MERGEABLE",
    unresolved_threads: 0,
    ...overrides,
  };
}

export function sessionPr(overrides: Partial<LiveworkSessionPR> = {}): LiveworkSessionPR {
  return {
    url: "https://github.com/acme/shop/pull/7",
    label: "shop#7",
    hidden: false,
    ready_to_merge: false,
    fixes: [],
    status: prStatus(),
    ...overrides,
  };
}
