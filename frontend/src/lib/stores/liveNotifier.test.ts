// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import type { LiveSession } from "../api/generated/index";
import type { LiveNotice, NotifyBridge } from "../components/live/notifyBridge.js";

const chime = vi.hoisted(() => vi.fn());
vi.mock("../components/live/chime.js", () => ({ playChime: chime }));

function session(): LiveSession {
  return {
    id: "s-1",
    pid: 1,
    cwd: "/work/shop",
    project: "shop",
    status: "waiting",
    status_from_registry: true,
    title: "Fix the login",
    preview: { assistant_is_newer: false, last_tools: [], message_count: 1 },
    pending_tool_use: true,
    stale: false,
    orphaned: false,
    terminal: { app: "iterm", app_name: "iTerm2" },
  };
}

function bridge() {
  return {
    kind: "web",
    permission: vi.fn(),
    request: vi.fn(),
    show: vi.fn<(notice: LiveNotice) => void>(),
  } satisfies NotifyBridge;
}

let focused: boolean;

async function load(prefs: Record<string, boolean>) {
  localStorage.setItem("agentsview-live-prefs", JSON.stringify(prefs));
  vi.resetModules();
  return import("./liveNotifier.svelte.js");
}

beforeEach(() => {
  chime.mockReset();
  focused = true;
  vi.spyOn(document, "hasFocus").mockImplementation(() => focused);
});

afterEach(() => {
  vi.restoreAllMocks();
  localStorage.clear();
});

describe("deliverLiveAlert", () => {
  it("notifies while the window is unattended, with the project and what it needs", async () => {
    const { deliverLiveAlert } = await load({ notifications: true, sound: false });
    const notify = bridge();
    focused = false;
    deliverLiveAlert(session(), "approval", notify);
    expect(notify.show).toHaveBeenCalledExactlyOnceWith({
      title: "shop",
      body: "Needs your approval: Fix the login",
      sessionId: "s-1",
      tag: "s-1:approval",
    });
    expect(chime).not.toHaveBeenCalled();
  });

  it("does not notify while the window is in front, unless always notify is on", async () => {
    const quiet = await load({ notifications: true, sound: true });
    const notify = bridge();
    quiet.deliverLiveAlert(session(), "finished-turn", notify);
    expect(notify.show).not.toHaveBeenCalled();
    // The chime still tells the user who is looking at the app.
    expect(chime).toHaveBeenCalledTimes(1);

    const always = await load({ notifications: true, alwaysNotify: true, sound: false });
    always.deliverLiveAlert(session(), "finished-turn", notify);
    expect(notify.show).toHaveBeenCalledTimes(1);
    expect(notify.show.mock.calls[0]![0].body).toBe("Finished its turn: Fix the login");
  });

  it("stays silent with notifications and sound off", async () => {
    const { deliverLiveAlert } = await load({ notifications: false, sound: false });
    const notify = bridge();
    focused = false;
    deliverLiveAlert(session(), "errored", notify);
    expect(notify.show).not.toHaveBeenCalled();
    expect(chime).not.toHaveBeenCalled();
  });
});
