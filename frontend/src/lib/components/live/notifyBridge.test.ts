import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { createNotifyBridge, WEB_NOTICE_MS, type LiveNotice } from "./notifyBridge.js";

const notice: LiveNotice = {
  title: "shop",
  body: "Needs your approval: Fix the login",
  sessionId: "s-1",
  tag: "s-1:approval",
};

/** A stand-in for the web Notification API that records what it shows. */
function webNotificationApi(permission: NotificationPermission) {
  const shown: { title: string; options: NotificationOptions; instance: FakeNotification }[] = [];
  class FakeNotification {
    static permission = permission;
    static requestPermission = vi.fn(async () => "granted" as NotificationPermission);
    onclick: (() => void) | null = null;
    close = vi.fn();
    constructor(title: string, options: NotificationOptions) {
      shown.push({ title, options, instance: this });
    }
  }
  return { Api: FakeNotification, shown };
}

beforeEach(() => vi.useFakeTimers());
afterEach(() => vi.useRealTimers());

describe("createNotifyBridge", () => {
  it("uses the desktop plugin inside the desktop app, not the webview's Notification", async () => {
    const web = webNotificationApi("granted");
    let actionHandler: ((event: unknown) => void) | undefined;
    const plugin = {
      isPermissionGranted: vi.fn(async () => true),
      requestPermission: vi.fn(async () => "granted"),
      sendNotification: vi.fn(),
      onAction: vi.fn(async (handler: (event: unknown) => void) => {
        actionHandler = handler;
      }),
    };
    const steps: string[] = [];
    const win = {
      unminimize: vi.fn(async () => void steps.push("unminimize")),
      show: vi.fn(async () => void steps.push("show")),
      setFocus: vi.fn(async () => void steps.push("focus")),
    };
    const host = {
      Notification: web.Api,
      __TAURI__: { notification: plugin, window: { getCurrentWindow: () => win } },
    } as unknown as Window;
    const opened: string[] = [];

    const bridge = createNotifyBridge(host, (id) => opened.push(id));
    expect(bridge.kind).toBe("desktop");
    bridge.show(notice);

    expect(plugin.onAction).toHaveBeenCalledTimes(1);
    expect(plugin.sendNotification).toHaveBeenCalledExactlyOnceWith({
      title: "shop",
      body: "Needs your approval: Fix the login",
      extra: { sessionId: "s-1" },
    });
    expect(web.shown).toEqual([]);

    // A click on the notice comes back as a plugin action.
    actionHandler!({ actionId: "tap", notification: { extra: { sessionId: "s-1" } } });
    await vi.advanceTimersByTimeAsync(0);
    expect(opened).toEqual(["s-1"]);
    expect(steps).toEqual(["unminimize", "show", "focus"]);

    // One listener serves every notice.
    bridge.show(notice);
    expect(plugin.onAction).toHaveBeenCalledTimes(1);
  });

  it("uses the web Notification API in a browser, and a click opens the card", () => {
    const web = webNotificationApi("granted");
    const focus = vi.fn();
    const host = { Notification: web.Api, focus } as unknown as Window;
    const opened: string[] = [];

    const bridge = createNotifyBridge(host, (id) => opened.push(id));
    expect(bridge.kind).toBe("web");
    bridge.show(notice);

    expect(web.shown).toHaveLength(1);
    expect(web.shown[0]!.title).toBe("shop");
    expect(web.shown[0]!.options).toEqual({
      body: "Needs your approval: Fix the login",
      tag: "s-1:approval",
      silent: true,
    });
    web.shown[0]!.instance.onclick!();
    expect(focus).toHaveBeenCalled();
    expect(opened).toEqual(["s-1"]);
  });

  it("closes a web notice after a while", async () => {
    const web = webNotificationApi("granted");
    createNotifyBridge({ Notification: web.Api } as unknown as Window, () => {}).show(notice);
    await vi.advanceTimersByTimeAsync(WEB_NOTICE_MS - 1);
    expect(web.shown[0]!.instance.close).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1);
    expect(web.shown[0]!.instance.close).toHaveBeenCalled();
  });

  it("shows nothing on the web without permission, and asks only while undecided", async () => {
    const undecided = webNotificationApi("default");
    const bridge = createNotifyBridge(
      { Notification: undecided.Api } as unknown as Window,
      () => {},
    );
    bridge.show(notice);
    expect(undecided.shown).toEqual([]);
    expect(await bridge.request()).toBe(true);
    expect(undecided.Api.requestPermission).toHaveBeenCalledTimes(1);

    const denied = webNotificationApi("denied");
    const blocked = createNotifyBridge({ Notification: denied.Api } as unknown as Window, () => {});
    expect(await blocked.request()).toBe(false);
    expect(denied.Api.requestPermission).not.toHaveBeenCalled();
  });

  it("does nothing where neither exists", async () => {
    const bridge = createNotifyBridge({} as Window, () => {});
    expect(bridge.kind).toBe("none");
    expect(await bridge.permission()).toBe("unsupported");
  });
});
