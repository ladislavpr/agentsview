import { createParser } from "eventsource-parser";
import { untrack } from "svelte";
import { SvelteSet } from "svelte/reactivity";
import {
  LiveService,
  type LiveApprovalsResponse,
  type LiveapprovalPending,
} from "../api/generated/index";
import {
  ApiError,
  AUTH_TOKEN_CHANGE_EVENT,
  isAbortError,
  parseContractJson,
  SERVER_URL_CHANGE_EVENT,
} from "../api/runtime.js";
import { m } from "../i18n/index.js";
import { failureMessage } from "../utils/failure.js";
import { liveNotifyBridge } from "./liveNotifier.svelte.js";
import { livePrefs } from "./livePrefs.svelte.js";
import { liveServerSettings } from "./liveServerSettings.svelte.js";

/** First delay before the approvals stream or the settings are tried
 * again after a failure; it doubles up to APPROVALS_RETRY_MAX_MS. */
export const APPROVALS_RETRY_BASE_MS = 1000;
export const APPROVALS_RETRY_MAX_MS = 30_000;

/** The delay before retry number `attempt` (0 first). */
function retryDelay(attempt: number): number {
  return Math.min(APPROVALS_RETRY_BASE_MS * 2 ** attempt, APPROVALS_RETRY_MAX_MS);
}

/**
 * Agent Session Control: the agent requests waiting for the user's answer
 * (an agent asking to resume a past session), as the server's approvals
 * stream (`/api/v1/live/approvals/events`) lists them. The dialog shows one
 * at a time, oldest first, until it is answered here or elsewhere, or
 * expires.
 */
class LiveApprovalsStore {
  /** The requests as the stream last listed them, oldest first. */
  list: LiveapprovalPending[] = $state.raw([]);
  /** The clock the countdown and the expiry read; ticks each second while
   * a request waits. */
  now = $state(Date.now());
  /** Why the last answer failed, for the request shown. */
  error: string | null = $state(null);
  answering = $state(false);

  // Requests answered from this window, hidden before the stream's next
  // list drops them.
  #answered = new SvelteSet<string>();

  /** The requests still to answer, oldest first. */
  pending: LiveapprovalPending[] = $derived(
    this.list.filter((a) => !this.#answered.has(a.id) && Date.parse(a.expires_at) > this.now),
  );

  /** The request the dialog shows. */
  current: LiveapprovalPending | null = $derived(this.pending[0] ?? null);

  /** Whole seconds until the request shown expires. */
  secondsLeft: number = $derived(
    this.current
      ? Math.max(0, Math.ceil((Date.parse(this.current.expires_at) - this.now) / 1000))
      : 0,
  );

  /** Answers the request shown. "Don't ask again" counts only with allow.
   * A request no longer waiting (404) closes quietly: nothing was resumed
   * by this answer. Another failure keeps it open with the reason. */
  async answer(allow: boolean, dontAskAgain = false): Promise<void> {
    const request = this.current;
    if (!request || this.answering) return;
    const body = { allow, dont_ask_again: allow && dontAskAgain };
    this.answering = true;
    this.error = null;
    try {
      await LiveService.postApiV1LiveApprovalsById({ id: request.id }, body);
      this.#answered.add(request.id);
      const settings = liveServerSettings.current;
      if (body.dont_ask_again && settings) {
        liveServerSettings.current = { ...settings, ask_before_agent_resume: false };
      }
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) {
        this.#answered.add(request.id);
      } else {
        this.error = m.live_approval_failed({ detail: failureMessage(err) });
      }
    } finally {
      this.answering = false;
    }
  }

  /** Forgets the answers of requests the stream no longer lists. */
  prune() {
    const listed = new Set(this.list.map((a) => a.id));
    for (const id of this.#answered) if (!listed.has(id)) this.#answered.delete(id);
  }

  /**
   * Follows the approvals stream until the returned function is called. It
   * reconnects with backoff when the stream ends or fails, and at once for
   * another server or token. While it listens, the server counts this
   * window as one that can answer agents. A 403 (a browser on another
   * machine) or a 503 (no local daemon) ends it: nobody here can answer.
   */
  listen(): () => void {
    let stopped = false;
    let controller: AbortController | null = null;
    let timer: ReturnType<typeof setTimeout> | null = null;
    let attempt = 0;

    const disconnect = () => {
      controller?.abort();
      controller = null;
      if (timer !== null) clearTimeout(timer);
      timer = null;
    };
    const retry = () => {
      if (stopped) return;
      timer = setTimeout(() => void connect(), retryDelay(attempt));
      attempt++;
    };
    const connect = async () => {
      disconnect();
      const current = new AbortController();
      controller = current;
      const { signal } = current;
      try {
        const response = await LiveService.getApiV1LiveApprovalsEvents({ signal });
        await readApprovals(response, (list) => {
          if (signal.aborted) return;
          this.list = list.approvals ?? [];
          attempt = 0;
        });
        if (signal.aborted) return;
        // The server closed the stream (a restart, say): follow it again.
        retry();
      } catch (err) {
        if (signal.aborted || isAbortError(err)) return;
        this.list = [];
        if (err instanceof ApiError && (err.status === 403 || err.status === 503)) return;
        retry();
      }
    };
    const onServerChange = () => {
      this.list = [];
      attempt = 0;
      void connect();
    };

    window.addEventListener(SERVER_URL_CHANGE_EVENT, onServerChange);
    window.addEventListener(AUTH_TOKEN_CHANGE_EVENT, onServerChange);
    void connect();
    return () => {
      stopped = true;
      disconnect();
      window.removeEventListener(SERVER_URL_CHANGE_EVENT, onServerChange);
      window.removeEventListener(AUTH_TOKEN_CHANGE_EVENT, onServerChange);
      this.list = [];
    };
  }
}

export const liveApprovals = new LiveApprovalsStore();

/** Reads `approvals` events from an SSE response until the stream ends. */
async function readApprovals(
  response: Response,
  onApprovals: (list: LiveApprovalsResponse) => void,
): Promise<void> {
  if (!response.body) return;
  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  const parser = createParser({
    onEvent: ({ event, data }) => {
      if (event === "approvals") onApprovals(parseContractJson<LiveApprovalsResponse>(data));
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

/** True when the user cannot see the window: a notice tells them. */
function windowUnattended(): boolean {
  return document.hidden || !document.hasFocus();
}

/** Reads the Live settings, again with backoff after a failure the next
 * try may not meet (a network error, a server error), until they load.
 * Returns the function that stops trying. */
function loadSettings(): () => void {
  let stopped = false;
  let timer: ReturnType<typeof setTimeout> | null = null;
  let attempt = 0;
  const load = async () => {
    timer = null;
    const settings = await liveServerSettings.load();
    if (stopped || settings !== null) return;
    const status = liveServerSettings.failedStatus;
    // A refusal (not this machine, no local daemon) stays a refusal.
    if (status !== null && status < 500) return;
    if (status === 503) return;
    timer = setTimeout(() => void load(), retryDelay(attempt));
    attempt++;
  };
  void load();
  return () => {
    stopped = true;
    if (timer !== null) clearTimeout(timer);
  };
}

/**
 * Keeps agent requests answerable from every page: follows the approvals
 * stream (also in a hidden window: it holds no session scans) while the
 * Live settings ask before an agent resumes a session, ticks the countdown
 * while a request waits, and posts a notice for a new request when the
 * window is not in front and notifications are on. Returns the function
 * that stops it.
 *
 * Only a caller on this machine reads the Live settings and gets the
 * requests, so a remote browser holds no stream for them.
 */
export function startLiveApprovals(): () => void {
  const stopLoading = loadSettings();
  const seen = new Set<string>();
  const stop = $effect.root(() => {
    $effect(() => {
      if (liveServerSettings.current?.ask_before_agent_resume !== true) return;
      return untrack(() => liveApprovals.listen());
    });
    $effect(() => {
      if (liveApprovals.list.length === 0) return;
      liveApprovals.now = Date.now();
      const timer = setInterval(() => (liveApprovals.now = Date.now()), 1000);
      return () => clearInterval(timer);
    });
    $effect(() => {
      const list = liveApprovals.list;
      untrack(() => liveApprovals.prune());
      for (const request of list) {
        if (seen.has(request.id)) continue;
        seen.add(request.id);
        if (livePrefs.current.notifications && windowUnattended()) {
          liveNotifyBridge().show({
            title: m.live_approval_title(),
            body: request.title?.trim() || request.folder,
            sessionId: "",
            tag: `approval:${request.id}`,
          });
        }
      }
    });
  });
  return () => {
    stopLoading();
    stop();
  };
}
