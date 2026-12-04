import { SessionsService, type LiveSession, type ResumeRequest } from "../api/generated/index";
import { ApiError } from "../api/runtime.js";
import { m } from "../i18n/index.js";
import { failureMessage } from "../utils/failure.js";
import { liveSessions } from "./live.svelte.js";
import { router } from "./router.svelte.js";

/** The resume opener that resumes a Claude session in a built-in terminal.
 * The server does not list it among the openers: the UI offers it itself. */
export const BUILTIN_OPENER_ID = "builtin";
/** How long a session that the server says runs already (resumed moments
 * ago) gets to show up in the live index before the page stops looking. */
export const RESUME_WAIT_MS = 30_000;

/** The session page shows the transcript or the session's terminal. */
export type SessionView = "transcript" | "terminal";

/** What the session page's Terminal view shows. */
export type TerminalViewState =
  /** A built-in terminal; `ended` when it ended while it showed here, so
   * its last output stays readable. */
  | { kind: "terminal"; id: string; ended: boolean }
  /** The session runs (or was just resumed) but its terminal is not known
   * yet. */
  | { kind: "looking" }
  /** The session runs in a terminal outside the app. */
  | { kind: "elsewhere"; live: LiveSession }
  /** Its built-in terminal ended. It is not shown again: an ended
   * terminal never comes back as if it ran. */
  | { kind: "ended" }
  | { kind: "not-running" };

export interface TerminalViewInput {
  /** The session in the live index, while it runs. */
  live: LiveSession | undefined;
  /** The built-in terminal opened for the session from this tab (Resume
   * here, Focus), before or besides the live index naming it. */
  opened: string | undefined;
  /** Whether a terminal is known to have ended or closed. */
  ended: (terminalId: string) => boolean;
  /** The terminal that ended while it showed on this page; it stays
   * readable after the live index drops the session. */
  kept: string | undefined;
  /** The server said the session runs, and the page waits for it. */
  awaiting: boolean;
}

export function terminalViewState(input: TerminalViewInput): TerminalViewState {
  const { live } = input;
  const builtin = live?.terminal.app === "builtin";
  const ids = [builtin ? live?.terminal.id : undefined, input.opened].filter(
    (id): id is string => !!id,
  );
  const running = ids.find((id) => !input.ended(id));
  if (running) return { kind: "terminal", id: running, ended: false };
  if (live && !builtin) return { kind: "elsewhere", live };
  // A resume found the session running: its new terminal outranks the
  // ended one.
  if (input.awaiting) return { kind: "looking" };
  if (input.kept && (ids.length === 0 || ids.includes(input.kept))) {
    return { kind: "terminal", id: input.kept, ended: true };
  }
  if (ids.length > 0) return { kind: "ended" };
  if (live) return { kind: "looking" };
  return { kind: "not-running" };
}

/**
 * The session page's Transcript / Terminal choice per session, the built-in
 * terminals opened from this tab, and the "Resume here" flow, which resumes
 * a Claude session in a built-in terminal and shows it.
 */
class SessionTerminalStore {
  /** The sessions being resumed here, while the request runs. */
  #resuming: Record<string, true> = $state({});
  #views: Record<string, SessionView> = $state({});
  #opened: Record<string, string> = $state({});
  #ended: Record<string, true> = $state({});
  /** Per session, the terminal that ended while its page showed it. */
  #kept: Record<string, string> = $state({});
  #awaiting: Record<string, true> = $state({});
  #errors: Record<string, string> = $state({});
  #awaitTimers = new Map<string, ReturnType<typeof setTimeout>>();

  /** The view the session page shows; the transcript unless the user,
   * Resume here or Focus picked the terminal. */
  view(sessionId: string): SessionView {
    return this.#views[sessionId] ?? "transcript";
  }

  setView(sessionId: string, view: SessionView) {
    this.#views[sessionId] = view;
  }

  /** Whether the session page offers the Terminal view: the session runs,
   * a terminal was opened for it here, or its terminal ended while the
   * page showed it. */
  offersTerminal(sessionId: string): boolean {
    return (
      liveSessions.byId.has(sessionId) ||
      this.#opened[sessionId] !== undefined ||
      this.#awaiting[sessionId] !== undefined ||
      this.#kept[sessionId] !== undefined
    );
  }

  state(sessionId: string): TerminalViewState {
    return terminalViewState({
      live: liveSessions.byId.get(sessionId),
      opened: this.#opened[sessionId],
      ended: (id) => this.#ended[id] !== undefined,
      kept: this.#kept[sessionId],
      awaiting: this.#awaiting[sessionId] !== undefined,
    });
  }

  /** Whether Resume here runs for the session. */
  resuming(sessionId: string): boolean {
    return this.#resuming[sessionId] !== undefined;
  }

  /** Why the last Resume here of the session failed, until the next one. */
  error(sessionId: string): string | null {
    return this.#errors[sessionId] ?? null;
  }

  /** Shows `terminalId` as the session's terminal, on the Terminal view. */
  show(sessionId: string, terminalId: string) {
    this.#opened[sessionId] = terminalId;
    delete this.#kept[sessionId];
    this.#views[sessionId] = "terminal";
    this.#stopAwaiting(sessionId);
  }

  /** Records that a terminal ended or was closed: it is not shown as
   * running again. `shownFor` names the session whose page showed it
   * running: its last output stays readable there until the user leaves
   * the session or resumes it. */
  markEnded(terminalId: string, shownFor?: string) {
    this.#ended[terminalId] = true;
    if (shownFor !== undefined) this.#kept[shownFor] = terminalId;
  }

  /** The user left the session's page: an ended terminal kept readable
   * there is not shown again. */
  leave(sessionId: string) {
    delete this.#kept[sessionId];
  }

  /**
   * Resumes the session in a built-in terminal and shows it. A session that
   * runs already shows its terminal instead. Returns the failure message,
   * or null when the terminal (or the running session) shows.
   */
  async resumeHere(sessionId: string): Promise<string | null> {
    if (this.resuming(sessionId)) return null;
    this.#resuming[sessionId] = true;
    delete this.#errors[sessionId];
    try {
      const resp = await SessionsService.postApiV1SessionsByIdResume({ id: sessionId }, {
        opener_id: BUILTIN_OPENER_ID,
      } satisfies ResumeRequest);
      if (resp.launched && resp.terminal_id) {
        this.show(sessionId, resp.terminal_id);
        return null;
      }
      return this.#fail(
        sessionId,
        m.live_resume_here_failed({ detail: resp.error || m.shared_failed_to_load() }),
      );
    } catch (err) {
      if (err instanceof ApiError && err.status === 409 && err.code === "session_running") {
        this.#showRunning(sessionId);
        return null;
      }
      if (err instanceof ApiError && (err.status === 501 || err.status === 503)) {
        return this.#fail(sessionId, m.live_resume_here_unavailable());
      }
      return this.#fail(sessionId, m.live_resume_here_failed({ detail: failureMessage(err) }));
    } finally {
      delete this.#resuming[sessionId];
    }
  }

  #fail(sessionId: string, message: string): string {
    this.#errors[sessionId] = message;
    return message;
  }

  /** The session runs already, or was resumed moments ago: show its
   * terminal, or where it runs, or wait for the live index to find it. */
  #showRunning(sessionId: string) {
    const live = liveSessions.byId.get(sessionId);
    if (live?.terminal.app === "builtin" && live.terminal.id) {
      this.show(sessionId, live.terminal.id);
      return;
    }
    this.#views[sessionId] = "terminal";
    if (live) return;
    this.#stopAwaiting(sessionId);
    this.#awaiting[sessionId] = true;
    this.#awaitTimers.set(
      sessionId,
      setTimeout(() => this.#stopAwaiting(sessionId), RESUME_WAIT_MS),
    );
  }

  #stopAwaiting(sessionId: string) {
    const timer = this.#awaitTimers.get(sessionId);
    if (timer !== undefined) clearTimeout(timer);
    this.#awaitTimers.delete(sessionId);
    delete this.#awaiting[sessionId];
  }
}

export const sessionTerminal = new SessionTerminalStore();

/** Focus on a session in a built-in terminal: the server raised no window,
 * so the app shows the terminal on the session's page. */
export function showBuiltinTerminal(sessionId: string, terminalId: string) {
  sessionTerminal.show(sessionId, terminalId);
  if (router.route !== "sessions" || router.sessionId !== sessionId) {
    router.navigateToSession(sessionId);
  }
}
