import type { LiveSession, LiveSessionStatus } from "../../api/generated/index";
import { waitingFor } from "./liveView.js";

/** A status change worth telling the user about. */
export type LiveAlert = "approval" | "question" | "reply" | "finished-turn" | "errored";

/** working → idle notifies only after the session stays idle this long:
 * Claude Code goes idle for a moment between the turns of one task. */
export const IDLE_SETTLE_MS = 6000;
/** A status the server guessed from the transcript (not Claude Code's own
 * registry) must hold this long before it notifies, as it can flicker. */
export const HEURISTIC_SETTLE_MS = 4000;

interface Pending {
  status: LiveSessionStatus;
  timer: ReturnType<typeof setTimeout>;
}

/**
 * Turns successive live snapshots into alerts: a session that starts
 * waiting on the user (approval or reply), finishes a turn (working, then
 * idle), or hits an error. A session seen for the first time never alerts,
 * so connecting does not replay every session's status.
 */
export class LiveTransitions {
  #last = new Map<string, LiveSessionStatus>();
  #latest = new Map<string, LiveSession>();
  #pending = new Map<string, Pending>();

  constructor(private readonly emit: (session: LiveSession, alert: LiveAlert) => void) {}

  update(sessions: readonly LiveSession[]) {
    const seen = new Set<string>();
    for (const session of sessions) {
      seen.add(session.id);
      this.#latest.set(session.id, session);
      const prev = this.#last.get(session.id);
      this.#last.set(session.id, session.status);
      const pending = this.#pending.get(session.id);
      if (pending && pending.status !== session.status) this.#cancel(session.id);
      if (prev === undefined || prev === session.status) continue;

      const alert = alertFor(prev, session);
      if (alert === null) continue;
      let delay = alert === "finished-turn" ? IDLE_SETTLE_MS : 0;
      if (!session.status_from_registry) delay = Math.max(delay, HEURISTIC_SETTLE_MS);
      if (delay === 0) {
        this.emit(session, alert);
        continue;
      }
      const id = session.id;
      const status = session.status;
      this.#pending.set(id, {
        status,
        timer: setTimeout(() => {
          this.#pending.delete(id);
          const latest = this.#latest.get(id);
          if (latest && latest.status === status)
            this.emit(latest, alertFor(prev, latest) ?? alert);
        }, delay),
      });
    }
    for (const id of this.#last.keys()) {
      if (seen.has(id)) continue;
      this.#last.delete(id);
      this.#latest.delete(id);
      this.#cancel(id);
    }
  }

  /** Forgets every session and drops alerts not yet shown. */
  reset() {
    for (const id of this.#pending.keys()) this.#cancel(id);
    this.#last.clear();
    this.#latest.clear();
  }

  #cancel(id: string) {
    const pending = this.#pending.get(id);
    if (!pending) return;
    clearTimeout(pending.timer);
    this.#pending.delete(id);
  }
}

function alertFor(prev: LiveSessionStatus, session: LiveSession): LiveAlert | null {
  switch (session.status) {
    case "waiting":
      return waitingFor(session);
    case "errored":
      return "errored";
    case "idle":
      return prev === "working" ? "finished-turn" : null;
    default:
      return null;
  }
}
