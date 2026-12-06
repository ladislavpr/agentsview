import { LiveService, type LiveNextActionRequest } from "../api/generated/index";
import { ApiError } from "../api/runtime.js";
import { m } from "../i18n/index.js";
import { nextActionBody } from "../components/live/liveWork.js";
import { failureMessage } from "../utils/failure.js";

export type NextActionKind = LiveNextActionRequest["kind"];

/** How long a sent next action shows "Sent". */
export const NEXT_ACTION_DONE_MS = 2000;

export interface NextActionState {
  /** The action on its way, as `kind target`. */
  busy: string | null;
  /** The action that was just sent. */
  done: string | null;
  error: string | null;
}

const IDLE: NextActionState = { busy: null, done: null, error: null };

export function actionKey(kind: NextActionKind, target: string): string {
  return `${kind} ${target}`;
}

/** The message for a next action the server refused. */
export function nextActionError(err: unknown): string {
  if (err instanceof ApiError) {
    if (err.status === 409 && err.code === "not_idle") return m.live_next_not_idle();
    if (err.status === 409 && err.code === "stale_work") return m.live_next_stale_work();
    if (err.status === 409 && err.code === "changed_files") return m.live_next_changed_files();
    if (err.status === 400) return m.live_next_stale();
    if (err.status === 403) return m.live_error_local_only();
    if (err.status === 404) return m.live_action_error_gone();
    if (err.status === 503) return m.live_action_error_unavailable();
  }
  return m.live_next_failed({ detail: failureMessage(err) });
}

/**
 * Agent Session Control: next actions (commit, open, fix or merge a pull
 * request) sent to idle sessions. The server types the prompt it builds
 * from the session's work; this store only names the action and target,
 * and keeps per session what is on its way, what was just sent, and why
 * the last one failed.
 */
class LiveNextActions {
  #states: Record<string, NextActionState> = $state({});
  #timers = new Map<string, ReturnType<typeof setTimeout>>();

  state(sessionId: string): NextActionState {
    return this.#states[sessionId] ?? IDLE;
  }

  /** Sends the action; resolves true when the server typed it. chosen is
   * what the user chose: the files they confirmed for commit_all, the
   * fixes they checked for fix_pr. */
  async send(
    sessionId: string,
    kind: NextActionKind,
    target: string,
    chosen?: string[],
  ): Promise<boolean> {
    if (this.state(sessionId).busy !== null) return false;
    const key = actionKey(kind, target);
    const timer = this.#timers.get(sessionId);
    if (timer !== undefined) clearTimeout(timer);
    this.#timers.delete(sessionId);
    this.#states[sessionId] = { busy: key, done: null, error: null };
    try {
      await LiveService.postApiV1LiveSessionsByIdNextAction(
        { id: sessionId },
        nextActionBody(kind, target, chosen),
      );
    } catch (err) {
      this.#states[sessionId] = { busy: null, done: null, error: nextActionError(err) };
      return false;
    }
    this.#states[sessionId] = { busy: null, done: key, error: null };
    this.#timers.set(
      sessionId,
      setTimeout(() => {
        this.#timers.delete(sessionId);
        if (this.#states[sessionId]?.done === key) delete this.#states[sessionId];
      }, NEXT_ACTION_DONE_MS),
    );
    return true;
  }
}

export const liveNextActions = new LiveNextActions();
