import { LiveService, type LivelifecycleSummary, type LiveSession } from "../api/generated/index";
import { ApiError } from "../api/runtime.js";
import { hasTranscript } from "../components/live/liveView.js";
import { liveServerSettings } from "./liveServerSettings.svelte.js";

/** Sessions that become due within this window go in one request. */
export const SUMMARY_BATCH_MS = 2000;
/** A session is summarized at most this often, and again only after its
 * transcript changed: each summary runs a model and spends tokens. */
export const SUMMARY_MIN_INTERVAL_MS = 60_000;
/** The most IDs one request takes (the server's limit). */
export const SUMMARY_MAX_IDS = 200;

type Summarizable = Pick<LiveSession, "id" | "last_activity">;

interface Requested {
  at: number;
  lastActivity: string | undefined;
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

/**
 * Agent Session Control: model-written summaries of the sessions the Live
 * view shows, while the Live settings allow them. Sessions are requested
 * in batches; each at most once a minute, and again only when its
 * transcript changed since (its last activity). Failures stay quiet: a
 * card without a summary shows its preview as before.
 */
class LiveSummaries {
  summaries: Record<string, LivelifecycleSummary> = $state({});
  /** Sessions whose summary is on its way. */
  pending: Record<string, true> = $state({});

  #requested = new Map<string, Requested>();
  #queue = new Map<string, string | undefined>();
  #timer: ReturnType<typeof setTimeout> | null = null;

  /** Queues the shown sessions that are due for a summary. */
  watch(sessions: readonly Summarizable[], now = Date.now()) {
    for (const session of sessions) {
      if (!hasTranscript(session)) continue;
      if (this.pending[session.id] || this.#queue.has(session.id)) continue;
      const last = this.#requested.get(session.id);
      const due =
        last === undefined ||
        (last.lastActivity !== session.last_activity && now - last.at >= SUMMARY_MIN_INTERVAL_MS);
      if (!due) continue;
      this.#queue.set(session.id, session.last_activity);
    }
    if (this.#queue.size > 0 && this.#timer === null) {
      this.#timer = setTimeout(() => {
        this.#timer = null;
        void this.#flush();
      }, SUMMARY_BATCH_MS);
    }
  }

  /** Drops what is queued, as when summaries are turned off. */
  stop() {
    if (this.#timer !== null) clearTimeout(this.#timer);
    this.#timer = null;
    this.#queue.clear();
  }

  async #flush() {
    const batch = [...this.#queue].slice(0, SUMMARY_MAX_IDS);
    for (const [id] of batch) this.#queue.delete(id);
    if (batch.length === 0) return;
    const at = Date.now();
    const pending = { ...this.pending };
    for (const [id, lastActivity] of batch) {
      this.#requested.set(id, { at, lastActivity });
      pending[id] = true;
    }
    this.pending = pending;
    const ids = batch.map(([id]) => id);
    try {
      const response = await LiveService.postApiV1LiveSummaries({ ids });
      const next = { ...this.summaries };
      for (const [id, result] of Object.entries(response.summaries ?? {})) {
        if (result.summary) next[id] = result.summary;
      }
      this.summaries = next;
    } catch (err) {
      // Turned off on the server meanwhile: read the settings again, so the
      // page stops asking.
      if (err instanceof ApiError && err.status === 409) void liveServerSettings.load(true);
    } finally {
      const rest = { ...this.pending };
      for (const id of ids) delete rest[id];
      this.pending = rest;
    }
    if (this.#queue.size > 0) {
      this.#timer = setTimeout(() => {
        this.#timer = null;
        void this.#flush();
      }, SUMMARY_BATCH_MS);
    }
  }
}

export const liveSummaries = new LiveSummaries();
