import {
  LiveService,
  type LiveCleanupRequest,
  type LiveCreateSessionRequest,
  type LivelifecycleCleanupResult,
  type LivelifecycleCloseResult,
  type LivelifecycleCreated,
  type LiveSession,
} from "../api/generated/index";
import { ApiError } from "../api/runtime.js";
import { m } from "../i18n/index.js";
import { failureMessage } from "../utils/failure.js";
import { isRecord } from "../utils/is-record.js";
import { liveRefusal } from "./liveRefusal.js";
import { showBuiltinTerminal } from "./sessionTerminal.svelte.js";

/** How long the Live page waits for a session started in a built-in
 * terminal to show up before it stops looking. */
export const NEW_SESSION_WAIT_MS = 60_000;

/** Ending a session from its card, and what happened to its tab. */
export type Teardown = "close" | "kill" | "cleanup";

/** A clean-up the server refused until the user confirms again: what it
 * found removing the worktree would lose, or the worktree it would remove
 * now that the session's is another one than the dialog showed. */
export type CleanupConflict =
  | { kind: "would_lose_work"; uncommitted: number; unpushedCommits: number }
  | { kind: "path_changed"; path: string };

export type TeardownOutcome =
  | { ok: true; notice: string }
  | { ok: false; error: string; status: number | null; conflict?: CleanupConflict };

function status(err: unknown): number | null {
  return err instanceof ApiError ? err.status : null;
}

function count(body: Record<string, unknown>, key: string): number {
  const value = body[key];
  return typeof value === "number" && value > 0 ? value : 0;
}

/** The confirmation a refused clean-up asks for, if its 409 asks one. */
export function cleanupConflict(err: unknown): CleanupConflict | null {
  if (!(err instanceof ApiError) || err.status !== 409 || !isRecord(err.body)) return null;
  if (err.code === "would_lose_work") {
    return {
      kind: "would_lose_work",
      uncommitted: count(err.body, "uncommitted"),
      unpushedCommits: count(err.body, "unpushed_commits"),
    };
  }
  const path = err.body.path;
  if (err.code === "path_changed" && typeof path === "string" && path) {
    return { kind: "path_changed", path };
  }
  return null;
}

/** What the card says after Close. */
export function closeNotice(result: LivelifecycleCloseResult): string {
  switch (result.terminal) {
    case "closed":
      return m.live_close_done_closed();
    case "left_open":
      return m.live_close_done_left_open();
    case "none":
      return m.live_close_done_none();
  }
}

/** What the card says after Clean up: the worktree went, and its branch
 * with it or not; a tab that stayed open is said too. */
export function cleanupNotice(result: LivelifecycleCleanupResult): string {
  const main = !result.branch
    ? m.live_cleanup_done()
    : result.branch_deleted
      ? m.live_cleanup_done_branch({ branch: result.branch })
      : m.live_cleanup_done_branch_kept({ branch: result.branch });
  return result.terminal === "left_open" ? `${main} ${m.live_cleanup_left_open()}` : main;
}

function teardownError(kind: Teardown, err: unknown): string {
  if (err instanceof ApiError && err.status === 404) return m.live_action_error_gone();
  if (err instanceof ApiError && err.status === 503) return m.live_lifecycle_unavailable();
  const refusal = liveRefusal(err);
  if (refusal) return refusal;
  const detail = failureMessage(err);
  switch (kind) {
    case "close":
      return m.live_close_failed({ detail });
    case "kill":
      return m.live_kill_failed({ detail });
    case "cleanup":
      return m.live_cleanup_failed({ detail });
  }
}

/** The message for a new session the server would not start. */
export function createError(err: unknown): string {
  if (err instanceof ApiError) {
    if (err.status === 501) return m.live_new_error_unsupported();
    if (err.status === 503) return m.live_lifecycle_unavailable();
  }
  const refusal = liveRefusal(err);
  if (refusal) return refusal;
  return m.live_new_error_failed({ detail: failureMessage(err) });
}

/** The notice after a session started: one in a built-in terminal opens
 * its page once it runs; elsewhere the notice names the folder. */
export function startedNotice(created: LivelifecycleCreated): string {
  if (created.terminal_id) return m.live_new_started_builtin();
  return created.worktree_created
    ? m.live_new_started_worktree({ path: created.path })
    : m.live_new_started({ path: created.path });
}

/** The session the snapshot shows in built-in terminal `terminalId`. */
export function sessionInTerminal(
  sessions: readonly LiveSession[],
  terminalId: string,
): LiveSession | undefined {
  return sessions.find((s) => s.terminal.app === "builtin" && s.terminal.id === terminalId);
}

/**
 * Agent Session Control: starting, ending and cleaning up sessions, and
 * reattaching a detached tmux session. The server builds every command;
 * the UI names the session or the folder.
 */
class LiveLifecycle {
  /** The sessions being ended, cleaned up or reattached, while the
   * request runs; each card has its own. */
  #busy: Record<string, Teardown | "reattach"> = $state({});
  /** The built-in terminal a new session starts in, until the snapshot
   * shows the session (then its page opens on the terminal). */
  awaiting: string | null = $state(null);

  #awaitTimer: ReturnType<typeof setTimeout> | null = null;

  /** What runs for the session now, if anything. */
  busy(id: string): Teardown | "reattach" | null {
    return this.#busy[id] ?? null;
  }

  /** Ends the session; a clean-up sends what the user confirmed: the
   * worktree folder the dialog showed, and whether they accepted losing
   * the work it named. */
  async teardown(
    id: string,
    kind: Teardown,
    cleanup: LiveCleanupRequest = {},
  ): Promise<TeardownOutcome> {
    this.#busy[id] = kind;
    try {
      if (kind === "close") {
        const result = await LiveService.postApiV1LiveSessionsByIdClose({ id });
        return { ok: true, notice: closeNotice(result) };
      }
      if (kind === "kill") {
        await LiveService.postApiV1LiveSessionsByIdKill({ id });
        return { ok: true, notice: m.live_kill_done() };
      }
      const result = await LiveService.postApiV1LiveSessionsByIdCleanup({ id }, cleanup);
      return { ok: true, notice: cleanupNotice(result) };
    } catch (err) {
      const conflict = kind === "cleanup" ? cleanupConflict(err) : null;
      return {
        ok: false,
        error: teardownError(kind, err),
        status: status(err),
        ...(conflict ? { conflict } : {}),
      };
    } finally {
      delete this.#busy[id];
    }
  }

  /** Opens a tab on the session's detached tmux session; one in the
   * built-in terminal shows on the session's page. Returns the failure. */
  async reattach(id: string): Promise<string | null> {
    this.#busy[id] = "reattach";
    try {
      const launched = await LiveService.postApiV1LiveSessionsByIdReattach({ id }, {});
      if (launched.terminal_id) showBuiltinTerminal(id, launched.terminal_id);
      return null;
    } catch (err) {
      if (err instanceof ApiError && err.status === 503) return m.live_lifecycle_unavailable();
      const refusal = liveRefusal(err);
      if (refusal) return refusal;
      return m.live_reattach_failed({ detail: failureMessage(err) });
    } finally {
      delete this.#busy[id];
    }
  }

  /** Starts a session. A built-in terminal is awaited: `found` opens it
   * once the snapshot shows its session. */
  async create(request: LiveCreateSessionRequest): Promise<LivelifecycleCreated> {
    const created = await LiveService.postApiV1LiveSessions(request);
    if (created.terminal_id) this.#await(created.terminal_id);
    return created;
  }

  /** Called with every snapshot while the Live page shows: opens the
   * awaited session's terminal once it appears. */
  found(sessions: readonly LiveSession[]) {
    if (this.awaiting === null) return;
    const session = sessionInTerminal(sessions, this.awaiting);
    if (!session) return;
    const terminalId = this.awaiting;
    this.stopAwaiting();
    showBuiltinTerminal(session.id, terminalId);
  }

  stopAwaiting() {
    if (this.#awaitTimer !== null) clearTimeout(this.#awaitTimer);
    this.#awaitTimer = null;
    this.awaiting = null;
  }

  #await(terminalId: string) {
    this.stopAwaiting();
    this.awaiting = terminalId;
    this.#awaitTimer = setTimeout(() => this.stopAwaiting(), NEW_SESSION_WAIT_MS);
  }
}

export const liveLifecycle = new LiveLifecycle();
