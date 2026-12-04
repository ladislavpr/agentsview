import type { LiveSession } from "../api/generated/index";
import { playChime } from "../components/live/chime.js";
import { sessionTitle } from "../components/live/liveView.js";
import { LiveTransitions, type LiveAlert } from "../components/live/liveTransitions.js";
import {
  createNotifyBridge,
  type LiveNotice,
  type NotifyBridge,
} from "../components/live/notifyBridge.js";
import { m } from "../i18n/index.js";
import { liveSessions } from "./live.svelte.js";
import { liveControl } from "./liveControl.svelte.js";
import { livePrefs } from "./livePrefs.svelte.js";
import { router } from "./router.svelte.js";

let bridge: NotifyBridge | null = null;

/** The notification bridge of this window (desktop plugin or web API). */
export function liveNotifyBridge(): NotifyBridge {
  bridge ??= createNotifyBridge(window, openFromNotice);
  return bridge;
}

/** A click on a notice: show the Live view with the session's card selected.
 * A notice about no session (an agent's request, which shows on any page)
 * only brings the window forward. */
function openFromNotice(sessionId: string) {
  if (!sessionId) return;
  if (router.route !== "live") router.navigate("live");
  liveControl.select(sessionId);
}

export function liveNotice(session: LiveSession, alert: LiveAlert): LiveNotice {
  const title = sessionTitle(session);
  let body: string;
  switch (alert) {
    case "approval":
      body = m.live_notify_approval({ title });
      break;
    case "question":
      body = m.live_notify_question({ title });
      break;
    case "reply":
      body = m.live_notify_reply({ title });
      break;
    case "finished-turn":
      body = m.live_notify_finished({ title });
      break;
    case "errored":
      body = m.live_notify_errored({ title });
      break;
  }
  return {
    title: session.project || title,
    body,
    sessionId: session.id,
    tag: `${session.id}:${alert}`,
  };
}

/** True when a notice would tell the user something they cannot see. */
function windowUnattended(): boolean {
  return document.hidden || !document.hasFocus();
}

/** What happens on an alert: the chime when sound is on, and a notice when
 * notifications are on and the window is unattended (or always notify). */
export function deliverLiveAlert(session: LiveSession, alert: LiveAlert, notify: NotifyBridge) {
  const prefs = livePrefs.current;
  if (prefs.sound) playChime();
  if (!prefs.notifications) return;
  if (!prefs.alwaysNotify && !windowUnattended()) return;
  notify.show(liveNotice(session, alert));
}

/**
 * Watches the live sessions for changes that need the user (a prompt, a
 * finished turn, an error) and tells them with a notification and a chime,
 * as the preferences say. While either is on, it keeps the live stream
 * open, also in a hidden tab or window. Returns the function that stops it.
 */
export function startLiveNotifier(): () => void {
  const notify = liveNotifyBridge();
  const transitions = new LiveTransitions((session, alert) =>
    deliverLiveAlert(session, alert, notify),
  );

  // Browsers ask for notification permission only from a user gesture, so
  // the first click or key press in the app asks while it is undecided.
  const askOnce = () => {
    window.removeEventListener("pointerdown", askOnce, true);
    window.removeEventListener("keydown", askOnce, true);
    if (livePrefs.current.notifications) void notify.request().catch(() => {});
  };
  window.addEventListener("pointerdown", askOnce, true);
  window.addEventListener("keydown", askOnce, true);

  const stopEffects = $effect.root(() => {
    $effect(() => {
      const { notifications, sound } = livePrefs.current;
      if (!notifications && !sound) return;
      return liveSessions.retain({ background: true });
    });
    $effect(() => {
      transitions.update(liveSessions.sessions);
    });
  });

  return () => {
    stopEffects();
    transitions.reset();
    window.removeEventListener("pointerdown", askOnce, true);
    window.removeEventListener("keydown", askOnce, true);
  };
}
