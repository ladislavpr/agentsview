import { untrack } from "svelte";
import { SvelteSet } from "svelte/reactivity";
import { LiveService, type LiveapprovalPending } from "../api/generated/index";
import { ApiError } from "../api/runtime.js";
import { m } from "../i18n/index.js";
import { failureMessage } from "../utils/failure.js";
import { liveSessions } from "./live.svelte.js";
import { liveNotifyBridge } from "./liveNotifier.svelte.js";
import { livePrefs } from "./livePrefs.svelte.js";
import { liveServerSettings } from "./liveServerSettings.svelte.js";

/**
 * Agent Session Control: the agent requests waiting for the user's answer
 * (an agent asking to resume a past session), as the live stream lists
 * them. The dialog shows one at a time, oldest first, until it is
 * answered here or elsewhere, or expires.
 */
class LiveApprovalsStore {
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
    liveSessions.approvals.filter(
      (a) => !this.#answered.has(a.id) && Date.parse(a.expires_at) > this.now,
    ),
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
    const listed = new Set(liveSessions.approvals.map((a) => a.id));
    for (const id of this.#answered) if (!listed.has(id)) this.#answered.delete(id);
  }
}

export const liveApprovals = new LiveApprovalsStore();

/** True when the user cannot see the window: a notice tells them. */
function windowUnattended(): boolean {
  return document.hidden || !document.hasFocus();
}

/**
 * Keeps agent requests answerable from every page: holds the live stream
 * (also in a hidden window) while the Live settings ask before an agent
 * resumes a session, ticks the countdown while a request waits, and posts
 * a notice for a new request when the window is not in front and
 * notifications are on. Returns the function that stops it.
 *
 * Only a caller on this machine reads the Live settings and gets the
 * requests, so a remote browser holds no stream for them.
 */
export function startLiveApprovals(): () => void {
  void liveServerSettings.load();
  const seen = new Set<string>();
  const stop = $effect.root(() => {
    $effect(() => {
      if (liveServerSettings.current?.ask_before_agent_resume !== true) return;
      return liveSessions.retain({ background: true });
    });
    $effect(() => {
      if (liveSessions.approvals.length === 0) return;
      liveApprovals.now = Date.now();
      const timer = setInterval(() => (liveApprovals.now = Date.now()), 1000);
      return () => clearInterval(timer);
    });
    $effect(() => {
      const list = liveSessions.approvals;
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
  return stop;
}
