import { createParser } from "eventsource-parser";
import {
  LiveService,
  type LiveApprovalsResponse,
  type LiveapprovalPending,
  type LiveSession,
  type LiveSnapshot,
} from "../api/generated/index";
import {
  ApiError,
  AUTH_TOKEN_CHANGE_EVENT,
  isAbortError,
  parseContractJson,
  SERVER_URL_CHANGE_EVENT,
} from "../api/runtime.js";
import { failureMessage } from "../utils/failure.js";

/** First reconnect delay after a failure; it doubles up to RETRY_MAX_MS. */
export const LIVE_RETRY_BASE_MS = 1000;
export const LIVE_RETRY_MAX_MS = 30_000;
/** How long the connection outlives its last user, so a page switch that
 * releases one user and retains another keeps the same stream. */
export const LIVE_RELEASE_DELAY_MS = 1000;

/**
 * Running Claude Code sessions on this machine, kept current by the server's
 * live stream (`/api/v1/live/events`). One connection per tab, opened while
 * something retains the store (the Live page, the session list) and closed
 * shortly after the last user releases it. The connection reads the
 * snapshot first, then follows the stream, and reconnects with backoff when
 * either fails. A 503 means this server cannot see the machine's processes
 * (read-only or detached archive): the store then stops until `retry()`.
 *
 * A hidden tab holds no stream, unless a background user (the live
 * notifier) retains the store: notifications must arrive while the tab or
 * the desktop window is hidden.
 *
 * The stream is read with fetch through the generated client, so it carries
 * the same Authorization header as every other API call.
 *
 * For a caller on this machine the stream also carries the agent requests
 * waiting for the user's answer (`approvals`), at once and on each change.
 */
class LiveSessionsStore {
  sessions: LiveSession[] = $state.raw([]);
  scannedAt: string | null = $state(null);
  /** True while the first snapshot of a connection is on its way. */
  loading = $state(false);
  /** The last failure, cleared by the next snapshot. */
  error: string | null = $state(null);
  /** The server answered 503: live sessions are not available there. */
  unavailable = $state(false);
  /** Agent requests waiting for the user's answer, oldest first, as the
   * stream last listed them. */
  approvals: LiveapprovalPending[] = $state.raw([]);

  byId: ReadonlyMap<string, LiveSession> = $derived(
    new Map(this.sessions.map((session) => [session.id, session])),
  );

  #users = 0;
  #backgroundUsers = 0;
  #running = false;
  #controller: AbortController | null = null;
  #retryTimer: ReturnType<typeof setTimeout> | null = null;
  #releaseTimer: ReturnType<typeof setTimeout> | null = null;
  #attempt = 0;

  /** Keeps the store connected until the returned function is called.
   * A `background` user also keeps the stream open while the tab is hidden. */
  retain(options: { background?: boolean } = {}): () => void {
    const background = options.background === true;
    this.#users++;
    if (background) this.#backgroundUsers++;
    if (this.#releaseTimer !== null) {
      clearTimeout(this.#releaseTimer);
      this.#releaseTimer = null;
    }
    if (!this.#running) this.#start();
    else if (background && this.#idle()) this.#reconnect();
    let released = false;
    return () => {
      if (released) return;
      released = true;
      this.#users--;
      if (background) {
        this.#backgroundUsers--;
        if (this.#hiddenWithoutStream()) this.#disconnect();
      }
      if (this.#users > 0) return;
      this.#releaseTimer = setTimeout(() => {
        this.#releaseTimer = null;
        if (this.#users === 0) this.#stop();
      }, LIVE_RELEASE_DELAY_MS);
    };
  }

  /** Reconnects now, also after a 503. */
  retry() {
    if (!this.#running) return;
    this.#attempt = 0;
    this.#reconnect();
  }

  #start() {
    this.#running = true;
    this.#attempt = 0;
    if (typeof window !== "undefined") {
      window.addEventListener(SERVER_URL_CHANGE_EVENT, this.#onServerChange);
      window.addEventListener(AUTH_TOKEN_CHANGE_EVENT, this.#onServerChange);
    }
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", this.#onVisibility);
    }
    this.#reconnect();
  }

  #stop() {
    this.#running = false;
    this.#disconnect();
    if (typeof window !== "undefined") {
      window.removeEventListener(SERVER_URL_CHANGE_EVENT, this.#onServerChange);
      window.removeEventListener(AUTH_TOKEN_CHANGE_EVENT, this.#onServerChange);
    }
    if (typeof document !== "undefined") {
      document.removeEventListener("visibilitychange", this.#onVisibility);
    }
    // Nothing keeps the list current any more, so nobody may read it as live.
    this.#clear();
  }

  #clear() {
    this.sessions = [];
    this.scannedAt = null;
    this.loading = false;
    this.error = null;
    this.unavailable = false;
    this.approvals = [];
  }

  #disconnect() {
    this.#controller?.abort();
    this.#controller = null;
    if (this.#retryTimer !== null) {
      clearTimeout(this.#retryTimer);
      this.#retryTimer = null;
    }
  }

  #reconnect() {
    this.#disconnect();
    // A hidden tab holds no stream: it would take one of the browser's few
    // connections per server that API reads need. Visibility reconnects.
    if (this.#hiddenWithoutStream()) return;
    void this.#connect();
  }

  #hiddenWithoutStream(): boolean {
    return typeof document !== "undefined" && document.hidden && this.#backgroundUsers === 0;
  }

  /** Running, but neither connected nor waiting to retry (a hidden tab). */
  #idle(): boolean {
    return this.#controller === null && this.#retryTimer === null && !this.unavailable;
  }

  #onVisibility = () => {
    if (!this.#running) return;
    if (this.#hiddenWithoutStream()) this.#disconnect();
    else if (!document.hidden && this.#idle()) this.#reconnect();
  };

  // Another server or token: the sessions shown belong to the old one.
  #onServerChange = () => {
    if (!this.#running) return;
    this.#clear();
    this.#attempt = 0;
    this.#reconnect();
  };

  async #connect() {
    const controller = new AbortController();
    this.#controller = controller;
    const { signal } = controller;
    if (this.scannedAt === null) this.loading = true;
    try {
      const snapshot = await LiveService.getApiV1LiveSessions({ signal });
      if (signal.aborted) return;
      this.#apply(snapshot);
      const response = await LiveService.getApiV1LiveEvents({ signal });
      await readSnapshots(
        response,
        (snapshot) => {
          if (!signal.aborted) this.#apply(snapshot);
        },
        (list) => {
          if (!signal.aborted) this.approvals = list.approvals ?? [];
        },
      );
      if (signal.aborted) return;
      // The server closed the stream (a restart, say): follow it again.
      this.#scheduleRetry(controller);
    } catch (err) {
      if (signal.aborted || isAbortError(err)) return;
      this.loading = false;
      if (err instanceof ApiError && err.status === 503) {
        this.unavailable = true;
        this.error = failureMessage(err);
        this.sessions = [];
        this.scannedAt = null;
        this.approvals = [];
        this.#controller = null;
        return;
      }
      this.error = failureMessage(err);
      this.#scheduleRetry(controller);
    }
  }

  #scheduleRetry(controller: AbortController) {
    if (this.#controller !== controller) return;
    this.#controller = null;
    const delay = Math.min(LIVE_RETRY_BASE_MS * 2 ** this.#attempt, LIVE_RETRY_MAX_MS);
    this.#attempt++;
    this.#retryTimer = setTimeout(() => {
      this.#retryTimer = null;
      this.#reconnect();
    }, delay);
  }

  #apply(snapshot: LiveSnapshot) {
    this.sessions = snapshot.sessions ?? [];
    this.scannedAt = snapshot.scanned_at;
    this.loading = false;
    this.error = null;
    this.unavailable = false;
    this.#attempt = 0;
  }
}

/** Reads `sessions` and `approvals` events from an SSE response until the
 * stream ends. */
async function readSnapshots(
  response: Response,
  onSnapshot: (snapshot: LiveSnapshot) => void,
  onApprovals: (list: LiveApprovalsResponse) => void,
): Promise<void> {
  if (!response.body) return;
  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  const parser = createParser({
    onEvent: ({ event, data }) => {
      if (event === "sessions") onSnapshot(parseContractJson<LiveSnapshot>(data));
      else if (event === "approvals") onApprovals(parseContractJson<LiveApprovalsResponse>(data));
    },
  });
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      parser.feed(decoder.decode(value, { stream: true }));
    }
  } finally {
    reader.releaseLock();
  }
}

export const liveSessions = new LiveSessionsStore();
