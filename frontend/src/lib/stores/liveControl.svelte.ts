import { LiveService, type LiveFocusResponse, type LiveSession } from "../api/generated/index";
import { ApiError } from "../api/runtime.js";
import { m } from "../i18n/index.js";
import { waitingFor } from "../components/live/liveView.js";
import { failureMessage } from "../utils/failure.js";
import { showBuiltinTerminal } from "./sessionTerminal.svelte.js";

/** What a card can do to its session's terminal. */
export type LiveAction = "focus" | "approve" | "reject" | "reply";

/** How long a selection must hold before its terminal window is raised, so
 * arrowing through cards does not shuffle every window on the way. */
export const LIVE_RAISE_DELAY_MS = 150;
/** How long a finished action shows its "Sent" state. */
export const LIVE_DONE_MS = 1500;

export interface LiveActionState {
  /** The action on its way to the server. */
  busy: LiveAction | null;
  /** The action that just succeeded, for a short confirmation. */
  done: LiveAction | null;
  /** Why the last action failed, until the next one starts. */
  error: string | null;
}

const IDLE: LiveActionState = { busy: null, done: null, error: null };

/** A session takes Approve (Return) and Reject (Escape) while a tool
 * permission prompt blocks on the user. A pending tool on a working session
 * is just running, so a key pressed then would land in whatever comes next;
 * a question has options of its own, which those keys would not answer. */
export function canApprove(session: LiveSession): boolean {
  return waitingFor(session) === "approval";
}

/** A session takes typed text between turns or at a prompt, but not while
 * it shows a question: typed digits would pick its options. */
export function canReply(session: LiveSession): boolean {
  if (session.status === "idle") return true;
  const waiting = waitingFor(session);
  return waiting === "approval" || waiting === "reply";
}

/** The message shown when `action` failed with `err`. The server's own
 * reason (409: ended, no known terminal, unsupported; 400: invalid input)
 * is readable as is; a vanished session and a server that cannot drive
 * terminals get a localized one. */
export function liveActionError(action: LiveAction, err: unknown): string {
  if (err instanceof ApiError && err.status === 404) return m.live_action_error_gone();
  if (err instanceof ApiError && err.status === 503) return m.live_action_error_unavailable();
  if (err instanceof ApiError && err.status === 403) return m.live_error_local_only();
  const detail = failureMessage(err);
  switch (action) {
    case "focus":
      return m.live_action_focus_failed({ detail });
    case "approve":
      return m.live_action_approve_failed({ detail });
    case "reject":
      return m.live_action_reject_failed({ detail });
    case "reply":
      return m.live_action_reply_failed({ detail });
  }
}

function send(id: string, action: LiveAction, text: string): Promise<unknown> {
  switch (action) {
    case "focus":
      return LiveService.postApiV1LiveSessionsByIdFocus({ id });
    case "approve":
      return LiveService.postApiV1LiveSessionsByIdKey({ id }, { key: "return" });
    case "reject":
      return LiveService.postApiV1LiveSessionsByIdKey({ id }, { key: "escape" });
    case "reply":
      return LiveService.postApiV1LiveSessionsByIdText({ id }, { text });
  }
}

/**
 * The Live view's selection and the actions it sends to running sessions'
 * terminals. One instance per tab, shared by the cards, the keyboard
 * shortcuts and the notifications (a click on one selects its card).
 */
class LiveControl {
  /** The selected session; it follows the session, not a position. */
  selectedId: string | null = $state(null);
  /** Asks the card of `id` to focus its reply box; `nonce` repeats a request. */
  replyRequest: { id: string; nonce: number } | null = $state(null);

  #states: Record<string, LiveActionState> = $state({});
  #raiseTimer: ReturnType<typeof setTimeout> | null = null;
  #doneTimers = new Map<string, ReturnType<typeof setTimeout>>();
  #raising = false;
  #raiseNext: string | null = null;

  state(id: string): LiveActionState {
    return this.#states[id] ?? IDLE;
  }

  /** Selects a card (or none). A new selection raises its terminal window
   * behind this one once it has held for LIVE_RAISE_DELAY_MS. */
  select(id: string | null) {
    const changed = id !== this.selectedId;
    this.selectedId = id;
    if (!changed) return;
    if (this.#raiseTimer !== null) clearTimeout(this.#raiseTimer);
    this.#raiseTimer = null;
    if (id === null) return;
    this.#raiseTimer = setTimeout(() => {
      this.#raiseTimer = null;
      // Only while this window has the keyboard: a raise must not pull
      // a terminal forward over whatever the user turned to instead.
      if (this.selectedId === id && document.hasFocus()) this.#raise(id);
    }, LIVE_RAISE_DELAY_MS);
  }

  requestReply(id: string) {
    this.replyRequest = { id, nonce: (this.replyRequest?.nonce ?? 0) + 1 };
  }

  /** Sends `action` to the session; resolves true when the server took it. */
  async run(id: string, action: LiveAction, text = ""): Promise<boolean> {
    if (this.state(id).busy !== null) return false;
    const timer = this.#doneTimers.get(id);
    if (timer !== undefined) clearTimeout(timer);
    this.#doneTimers.delete(id);
    this.#states[id] = { busy: action, done: null, error: null };
    try {
      const result = await send(id, action, text);
      // A session in a built-in terminal has no window to raise: the
      // server names its terminal and the app shows it.
      const builtin = action === "focus" ? (result as LiveFocusResponse | undefined) : undefined;
      if (builtin?.builtin_terminal) showBuiltinTerminal(id, builtin.builtin_terminal);
    } catch (err) {
      this.#states[id] = { busy: null, done: null, error: liveActionError(action, err) };
      return false;
    }
    this.#states[id] = { busy: null, done: action, error: null };
    this.#doneTimers.set(
      id,
      setTimeout(() => {
        this.#doneTimers.delete(id);
        if (this.#states[id]?.done === action) delete this.#states[id];
      }, LIVE_DONE_MS),
    );
    return true;
  }

  /** One raise at a time, newest selection last: a slow raise of an earlier
   * card must not finish after the current card's and leave the wrong
   * window in front. */
  #raise(id: string) {
    this.#raiseNext = id;
    if (this.#raising) return;
    void this.#pumpRaise();
  }

  async #pumpRaise() {
    while (this.#raiseNext !== null) {
      const id = this.#raiseNext;
      this.#raiseNext = null;
      this.#raising = true;
      try {
        await LiveService.postApiV1LiveSessionsByIdRaise({ id });
      } catch {
        // Best effort: a terminal that cannot raise stays where it is.
      } finally {
        this.#raising = false;
      }
    }
  }
}

export const liveControl = new LiveControl();
