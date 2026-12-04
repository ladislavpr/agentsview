import { LiveService, type LivelifecycleSummary, type LiveSession } from "../api/generated/index";
import { ApiError } from "../api/runtime.js";
import { hasTranscript } from "../components/live/liveView.js";
import { liveServerSettings } from "./liveServerSettings.svelte.js";

/** Sessions that become due within this window start together. */
export const SUMMARY_BATCH_MS = 2000;
/** A session is summarized at most this often, and again only after its
 * transcript changed: each summary runs a model and spends tokens. */
export const SUMMARY_MIN_INTERVAL_MS = 60_000;
/** A summary that failed is asked for again after this long. */
export const SUMMARY_RETRY_MS = 120_000;
/** The most summaries in flight at once, as many as the server runs in
 * parallel: one request per session, so each card updates when its own
 * summary arrives. */
export const SUMMARY_CONCURRENCY = 3;

type Summarizable = Pick<LiveSession, "id" | "last_activity">;

interface Requested {
  at: number;
  lastActivity: string | undefined;
  failed: boolean;
}

/** Whether a summary made from the transcript as of `basedOn` is older
 * than the transcript's last change. */
export function summaryOutdated(
  summary: LivelifecycleSummary,
  lastActivity: string | undefined,
): boolean {
  if (!lastActivity) return false;
  return Date.parse(summary.based_on) < Date.parse(lastActivity);
}

/** How long until a session is due for a summary: 0 now, Infinity until
 * its transcript changes. */
function waitFor(session: Summarizable, last: Requested | undefined, now: number): number {
  if (last === undefined) return 0;
  if (last.failed) return Math.max(0, last.at + SUMMARY_RETRY_MS - now);
  if (last.lastActivity === session.last_activity) return Infinity;
  return Math.max(0, last.at + SUMMARY_MIN_INTERVAL_MS - now);
}

/**
 * Agent Session Control: model-written summaries of the sessions the Live
 * view shows, while the Live settings allow them. Each session is asked
 * for at most once a minute, and again only when its transcript changed
 * since (its last activity); a session that changed sooner is asked for
 * when its minute is up. A failed summary is asked for again after
 * SUMMARY_RETRY_MS. Failures stay quiet: a card without a summary shows
 * its preview as before.
 */
class LiveSummaries {
  summaries: Record<string, LivelifecycleSummary> = $state({});
  /** Sessions whose summary is on its way. */
  pending: Record<string, true> = $state({});

  #requested = new Map<string, Requested>();
  #queue = new Map<string, string | undefined>();
  #running = 0;
  #timer: ReturnType<typeof setTimeout> | null = null;
  /** Wakes the store when the next waiting session becomes due. */
  #recheck: ReturnType<typeof setTimeout> | null = null;
  #shown: readonly Summarizable[] = [];

  /** Queues the shown sessions that are due for a summary. */
  watch(sessions: readonly Summarizable[], now = Date.now()) {
    this.#shown = sessions;
    let next = Infinity;
    for (const session of sessions) {
      if (!hasTranscript(session)) continue;
      if (this.pending[session.id] || this.#queue.has(session.id)) continue;
      const wait = waitFor(session, this.#requested.get(session.id), now);
      if (wait === 0) this.#queue.set(session.id, session.last_activity);
      else next = Math.min(next, wait);
    }
    this.#scheduleRecheck(next);
    if (this.#queue.size > 0 && this.#timer === null) {
      this.#timer = setTimeout(() => {
        this.#timer = null;
        this.#pump();
      }, SUMMARY_BATCH_MS);
    }
  }

  /** Drops what is queued and waiting, as when summaries are turned off or
   * the page closes. Requests in flight still land. */
  stop() {
    if (this.#timer !== null) clearTimeout(this.#timer);
    this.#timer = null;
    this.#scheduleRecheck(Infinity);
    this.#queue.clear();
    this.#shown = [];
  }

  #scheduleRecheck(wait: number) {
    if (this.#recheck !== null) clearTimeout(this.#recheck);
    this.#recheck = null;
    if (!Number.isFinite(wait)) return;
    this.#recheck = setTimeout(() => {
      this.#recheck = null;
      this.watch(this.#shown);
    }, wait);
  }

  /** Starts queued requests while fewer than SUMMARY_CONCURRENCY run. */
  #pump() {
    while (this.#running < SUMMARY_CONCURRENCY) {
      const first = this.#queue.entries().next();
      if (first.done) return;
      const [id, lastActivity] = first.value;
      this.#queue.delete(id);
      this.#running++;
      void this.#fetch(id, lastActivity).finally(() => {
        this.#running--;
        this.#pump();
      });
    }
  }

  async #fetch(id: string, lastActivity: string | undefined) {
    const at = Date.now();
    this.#requested.set(id, { at, lastActivity, failed: false });
    this.pending = { ...this.pending, [id]: true };
    let failed = true;
    try {
      const response = await LiveService.postApiV1LiveSummaries({ ids: [id] });
      const summary = response.summaries?.[id]?.summary;
      if (summary) {
        this.summaries = { ...this.summaries, [id]: summary };
        failed = false;
      }
    } catch (err) {
      // Turned off on the server meanwhile: read the settings again, so the
      // page stops asking.
      if (err instanceof ApiError && err.status === 409) void liveServerSettings.load(true);
    } finally {
      if (failed) this.#requested.set(id, { at, lastActivity, failed: true });
      const rest = { ...this.pending };
      delete rest[id];
      this.pending = rest;
    }
    // A failed session waits for its retry, and one that changed while it
    // was asked for waits for its minute: wake the store for them.
    this.watch(this.#shown);
  }
}

export const liveSummaries = new LiveSummaries();
