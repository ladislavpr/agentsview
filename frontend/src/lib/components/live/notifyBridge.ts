/**
 * Shows system notifications from the web app and from the desktop app.
 *
 * The desktop app's webview has no working Notification API of its own: it
 * goes through tauri-plugin-notification, which the app exposes as
 * `window.__TAURI__.notification` (`withGlobalTauri`). A click there comes
 * back as a plugin action rather than a DOM event, and the window is
 * brought forward through `window.__TAURI__.window`. A browser uses the web
 * Notification API.
 */

export interface LiveNotice {
  title: string;
  body: string;
  /** The session the notice is about; a click selects its card. Empty for
   * a notice about no session, whose click only brings the window forward. */
  sessionId: string;
  /** Notices with the same tag replace each other (web only). */
  tag: string;
}

export type NotifyPermission = "granted" | "denied" | "default" | "unsupported";

export interface NotifyBridge {
  kind: "desktop" | "web" | "none";
  permission(): Promise<NotifyPermission>;
  /** Asks for permission where it is still undecided; true when granted. */
  request(): Promise<boolean>;
  show(notice: LiveNotice): void;
}

interface TauriActionEvent {
  notification?: { extra?: Record<string, unknown> };
}

interface TauriNotificationApi {
  isPermissionGranted(): Promise<boolean>;
  requestPermission(): Promise<string>;
  sendNotification(options: {
    title: string;
    body?: string;
    extra?: Record<string, unknown>;
  }): void;
  onAction(handler: (event: TauriActionEvent) => void): Promise<unknown>;
}

interface TauriWindowApi {
  getCurrentWindow(): {
    show(): Promise<void>;
    unminimize(): Promise<void>;
    setFocus(): Promise<void>;
  };
}

interface TauriGlobal {
  notification?: TauriNotificationApi;
  window?: TauriWindowApi;
}

/** Closes a web notice after this long; the system keeps it in its list. */
export const WEB_NOTICE_MS = 5000;

/** Picks the desktop plugin when the app runs inside the desktop shell,
 * else the web API, else nothing. `onOpen` runs when a notice is clicked,
 * after the window has been brought forward. */
export function createNotifyBridge(
  host: Window,
  onOpen: (sessionId: string) => void,
): NotifyBridge {
  const tauri = (host as Window & { __TAURI__?: TauriGlobal }).__TAURI__;
  if (tauri?.notification) return desktopBridge(tauri.notification, tauri.window, onOpen);
  if ("Notification" in host) return webBridge(host, onOpen);
  return {
    kind: "none",
    permission: async () => "unsupported",
    request: async () => false,
    show: () => {},
  };
}

function desktopBridge(
  api: TauriNotificationApi,
  windowApi: TauriWindowApi | undefined,
  onOpen: (sessionId: string) => void,
): NotifyBridge {
  let listening = false;
  function listen() {
    if (listening) return;
    listening = true;
    // A listener must exist before a notice is shown, or the plugin shows
    // it without reporting its click.
    void api
      .onAction((event) => {
        const sessionId = event.notification?.extra?.sessionId;
        if (typeof sessionId !== "string") return;
        const win = windowApi?.getCurrentWindow();
        if (win)
          void win
            .unminimize()
            .then(() => win.show())
            .then(() => win.setFocus());
        onOpen(sessionId);
      })
      .catch(() => {
        listening = false;
      });
  }
  return {
    kind: "desktop",
    async permission() {
      return (await api.isPermissionGranted()) ? "granted" : "default";
    },
    async request() {
      if (await api.isPermissionGranted()) return true;
      return (await api.requestPermission()) === "granted";
    },
    show(notice) {
      listen();
      api.sendNotification({
        title: notice.title,
        body: notice.body,
        extra: { sessionId: notice.sessionId },
      });
    },
  };
}

function webBridge(host: Window, onOpen: (sessionId: string) => void): NotifyBridge {
  const Api = (host as Window & typeof globalThis).Notification;
  return {
    kind: "web",
    async permission() {
      return Api.permission;
    },
    async request() {
      if (Api.permission === "granted") return true;
      if (Api.permission === "denied") return false;
      return (await Api.requestPermission()) === "granted";
    },
    show(notice) {
      if (Api.permission !== "granted") return;
      const shown = new Api(notice.title, { body: notice.body, tag: notice.tag, silent: true });
      shown.onclick = () => {
        host.focus();
        shown.close();
        onOpen(notice.sessionId);
      };
      setTimeout(() => shown.close(), WEB_NOTICE_MS);
    },
  };
}
