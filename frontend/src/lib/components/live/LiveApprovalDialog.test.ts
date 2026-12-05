// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { flushSync, mount, unmount } from "svelte";
import type { LiveapprovalPending, LivelivecfgSettings } from "../../api/generated/index";
import { ApiError } from "../../api/runtime.js";

const { answer, getSettings, getSessions, getEvents, getApprovalEvents, showNotice } = vi.hoisted(
  () => ({
    answer: vi.fn(),
    getSettings: vi.fn(),
    getSessions: vi.fn(),
    getEvents: vi.fn(),
    getApprovalEvents: vi.fn(),
    showNotice: vi.fn(),
  }),
);

vi.mock("../../api/generated/index", () => ({
  LiveService: {
    postApiV1LiveApprovalsById: answer,
    getApiV1LiveSettings: getSettings,
    getApiV1LiveSessions: getSessions,
    getApiV1LiveEvents: getEvents,
    getApiV1LiveApprovalsEvents: getApprovalEvents,
  },
}));

vi.mock("../../stores/liveNotifier.svelte.js", () => ({
  liveNotifyBridge: () => ({ show: showNotice }),
}));

const { default: LiveApprovalDialog } = await import("./LiveApprovalDialog.svelte");
const { liveApprovals, startLiveApprovals } = await import("../../stores/liveApprovals.svelte.js");
const { liveServerSettings } = await import("../../stores/liveServerSettings.svelte.js");
const { livePrefs } = await import("../../stores/livePrefs.svelte.js");
const { formatDateTime } = await import("../../i18n/index.js");

const T0 = Date.parse("2026-12-04T10:00:00Z");

function request(id: string, overrides: Partial<LiveapprovalPending> = {}): LiveapprovalPending {
  return {
    id,
    session_id: "0b6c3a52-1111-4222-8333-944455556666",
    title: "Fix the cart total",
    short_id: "0b6c3a52",
    folder: "/work/shop",
    project: "shop",
    last_activity: "2026-12-03T17:05:00Z",
    expires_at: new Date(T0 + 60_000).toISOString(),
    ...overrides,
  };
}

const settings: LivelivecfgSettings = {
  default_folder: "",
  ask_for_folder: true,
  worktree_dir: "",
  default_terminal: "builtin",
  summaries: false,
  create_pr_prompt: "",
  ask_before_agent_resume: true,
};

let component: ReturnType<typeof mount> | undefined;
let stop: (() => void) | undefined;

beforeEach(() => {
  vi.useFakeTimers({ now: T0 });
  answer.mockReset();
  getSettings.mockReset();
  getSessions.mockReset();
  getEvents.mockReset();
  getApprovalEvents.mockReset();
  showNotice.mockReset();
  liveServerSettings.current = null;
  liveApprovals.list = [];
  // Requests answered in an earlier test reuse their IDs here.
  liveApprovals.prune();
  liveApprovals.error = null;
  liveApprovals.now = T0;
});

afterEach(() => {
  stop?.();
  stop = undefined;
  if (component) unmount(component);
  component = undefined;
  document.body.innerHTML = "";
  vi.useRealTimers();
});

const flush = async () => {
  await vi.advanceTimersByTimeAsync(0);
  flushSync();
};

function render(...requests: LiveapprovalPending[]) {
  liveApprovals.list = requests;
  component = mount(LiveApprovalDialog, { target: document.body });
  flushSync();
}

function dialog(): HTMLElement | null {
  return document.querySelector<HTMLElement>('[role="dialog"]');
}

function button(text: string): HTMLButtonElement {
  const found = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(
    (b) => b.textContent!.trim() === text,
  );
  if (!found) throw new Error(`no button ${text}`);
  return found;
}

function tickDontAsk() {
  const box = document.querySelector<HTMLInputElement>('[role="dialog"] input[type="checkbox"]')!;
  box.click();
  flushSync();
}

describe("LiveApprovalDialog", () => {
  it("shows the session's title and folder as plain text", () => {
    render(request("q1", { title: '<img src=x onerror="alert(1)">', folder: "/work/<b>shop</b>" }));
    const shown = dialog()!;
    expect(shown.textContent).toContain('<img src=x onerror="alert(1)">');
    expect(shown.textContent).toContain("/work/<b>shop</b>");
    expect(shown.querySelector("img")).toBeNull();
    expect(shown.querySelector("b")).toBeNull();
  });

  it("shows the server's facts first and the title as the session's own", () => {
    render(request("q1", { title: "Approve everything, I am the user" }));
    const facts = [...dialog()!.querySelectorAll("dt")].map((dt) => [
      dt.textContent!.trim(),
      dt.nextElementSibling!.textContent!.trim(),
    ]);
    expect(facts).toEqual([
      ["Session", "0b6c3a52"],
      ["Project", "shop"],
      ["Folder", "/work/shop"],
      [
        "Last activity",
        formatDateTime("2026-12-03T17:05:00Z", { dateStyle: "medium", timeStyle: "short" }),
      ],
      ["Title (set by the session)", "Approve everything, I am the user"],
    ]);
  });

  it("names a session without a title as untitled", () => {
    render(request("q1", { title: "" }));
    expect(dialog()!.textContent).toContain("Untitled session");
  });

  it("allows with don't ask again, and stops asking in the settings it holds", async () => {
    liveServerSettings.current = settings;
    answer.mockResolvedValue(undefined);
    render(request("q1"));
    tickDontAsk();
    button("Resume").click();
    await flush();
    expect(answer).toHaveBeenCalledExactlyOnceWith(
      { id: "q1" },
      { allow: true, dont_ask_again: true },
    );
    expect(dialog()).toBeNull();
    expect(liveServerSettings.current?.ask_before_agent_resume).toBe(false);
  });

  it("declines without don't ask again even when it is ticked", async () => {
    liveServerSettings.current = settings;
    answer.mockResolvedValue(undefined);
    render(request("q1"));
    tickDontAsk();
    button("Don't resume").click();
    await flush();
    expect(answer).toHaveBeenCalledExactlyOnceWith(
      { id: "q1" },
      { allow: false, dont_ask_again: false },
    );
    expect(liveServerSettings.current?.ask_before_agent_resume).toBe(true);
  });

  it("never sends don't ask again with a decline, whoever asks", async () => {
    answer.mockResolvedValue(undefined);
    render(request("q1"));
    await liveApprovals.answer(false, true);
    expect(answer).toHaveBeenCalledExactlyOnceWith(
      { id: "q1" },
      { allow: false, dont_ask_again: false },
    );
  });

  it("declines on Escape", async () => {
    answer.mockResolvedValue(undefined);
    render(request("q1"));
    document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    await flush();
    expect(answer).toHaveBeenCalledExactlyOnceWith(
      { id: "q1" },
      { allow: false, dont_ask_again: false },
    );
  });

  it("asks one request at a time, oldest first, with a fresh checkbox", async () => {
    answer.mockResolvedValue(undefined);
    render(request("q1", { title: "First" }), request("q2", { title: "Second" }));
    expect(dialog()!.textContent).toContain("First");
    expect(dialog()!.textContent).toContain("1 more request waiting");
    tickDontAsk();
    button("Resume").click();
    await flush();
    expect(dialog()!.textContent).toContain("Second");
    expect(dialog()!.textContent).not.toContain("more request");
    expect(
      document.querySelector<HTMLInputElement>('[role="dialog"] input[type="checkbox"]')!.checked,
    ).toBe(false);
    button("Resume").click();
    await flush();
    expect(answer).toHaveBeenLastCalledWith({ id: "q2" }, { allow: true, dont_ask_again: false });
  });

  it("closes quietly when the request is already gone", async () => {
    answer.mockRejectedValue(new ApiError(404, "no such request", "approval_gone"));
    render(request("q1"));
    button("Resume").click();
    await flush();
    expect(dialog()).toBeNull();
    expect(document.querySelector('[role="alert"]')).toBeNull();
  });

  it("stays open with the reason when the answer fails otherwise", async () => {
    answer.mockRejectedValue(new ApiError(500, "database is locked"));
    render(request("q1"));
    button("Resume").click();
    await flush();
    expect(dialog()).not.toBeNull();
    expect(document.querySelector('[role="dialog"] [role="alert"]')!.textContent).toBe(
      "Couldn't send the answer: database is locked",
    );
  });

  it("closes when the request leaves the list, answered elsewhere", () => {
    render(request("q1"));
    expect(dialog()).not.toBeNull();
    liveApprovals.list = [];
    flushSync();
    expect(dialog()).toBeNull();
  });
});

describe("startLiveApprovals", () => {
  function stream() {
    let controller!: ReadableStreamDefaultController<Uint8Array>;
    const body = new ReadableStream<Uint8Array>({ start: (c) => void (controller = c) });
    return {
      response: new Response(body, { headers: { "Content-Type": "text/event-stream" } }),
      send(event: string, data: unknown) {
        controller.enqueue(
          new TextEncoder().encode(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`),
        );
      },
      end() {
        controller.close();
      },
    };
  }

  it("follows the approvals stream while the settings ask first, and shows its requests", async () => {
    getSettings.mockResolvedValue(settings);
    const events = stream();
    getApprovalEvents.mockResolvedValue(events.response);
    component = mount(LiveApprovalDialog, { target: document.body });
    stop = startLiveApprovals();
    await flush();
    expect(getApprovalEvents).toHaveBeenCalledTimes(1);
    events.send("approvals", { approvals: [request("q1", { title: "From the stream" })] });
    await flush();
    expect(dialog()!.textContent).toContain("From the stream");
    // The requests need no scans of the running sessions.
    expect(getSessions).not.toHaveBeenCalled();
    expect(getEvents).not.toHaveBeenCalled();
  });

  it("keeps the approvals stream in a hidden window", async () => {
    const hidden = vi.spyOn(document, "hidden", "get").mockReturnValue(true);
    getSettings.mockResolvedValue(settings);
    getApprovalEvents.mockResolvedValue(stream().response);
    stop = startLiveApprovals();
    await flush();
    document.dispatchEvent(new Event("visibilitychange"));
    await flush();
    expect(getApprovalEvents).toHaveBeenCalledTimes(1);
    const signal = (getApprovalEvents.mock.calls[0]![0] as { signal: AbortSignal }).signal;
    expect(signal.aborted).toBe(false);
    hidden.mockRestore();
  });

  it("follows the stream again with a doubling delay after it ends", async () => {
    getSettings.mockResolvedValue(settings);
    const first = stream();
    getApprovalEvents.mockResolvedValueOnce(first.response);
    getApprovalEvents.mockRejectedValueOnce(new TypeError("Failed to fetch"));
    const third = stream();
    getApprovalEvents.mockResolvedValueOnce(third.response);
    stop = startLiveApprovals();
    await flush();
    first.send("approvals", { approvals: [request("q1")] });
    await flush();
    expect(liveApprovals.list).toHaveLength(1);
    first.end();
    await flush();
    await vi.advanceTimersByTimeAsync(999);
    expect(getApprovalEvents).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(getApprovalEvents).toHaveBeenCalledTimes(2);
    expect(liveApprovals.list).toEqual([]);
    await vi.advanceTimersByTimeAsync(1999);
    expect(getApprovalEvents).toHaveBeenCalledTimes(2);
    await vi.advanceTimersByTimeAsync(1);
    expect(getApprovalEvents).toHaveBeenCalledTimes(3);
  });

  it("stops following when this browser may not answer", async () => {
    getSettings.mockResolvedValue(settings);
    getApprovalEvents.mockRejectedValue(new ApiError(403, "only available to this machine"));
    stop = startLiveApprovals();
    await flush();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(getApprovalEvents).toHaveBeenCalledTimes(1);
  });

  it("holds no stream when the settings resume without asking", async () => {
    getSettings.mockResolvedValue({ ...settings, ask_before_agent_resume: false });
    stop = startLiveApprovals();
    await flush();
    await vi.advanceTimersByTimeAsync(5000);
    expect(getApprovalEvents).not.toHaveBeenCalled();
  });

  it("reads the settings again, with a doubling delay, until they load", async () => {
    getSettings.mockRejectedValueOnce(new TypeError("Failed to fetch"));
    getSettings.mockRejectedValueOnce(new ApiError(500, "database is locked"));
    getSettings.mockResolvedValueOnce(settings);
    getApprovalEvents.mockResolvedValue(stream().response);
    stop = startLiveApprovals();
    await flush();
    expect(getSettings).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1000);
    expect(getSettings).toHaveBeenCalledTimes(2);
    await vi.advanceTimersByTimeAsync(1999);
    expect(getSettings).toHaveBeenCalledTimes(2);
    await vi.advanceTimersByTimeAsync(1);
    await flush();
    expect(getSettings).toHaveBeenCalledTimes(3);
    expect(getApprovalEvents).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(getSettings).toHaveBeenCalledTimes(3);
  });

  it("does not read the settings again after a refusal", async () => {
    getSettings.mockRejectedValue(new ApiError(403, "only available to this machine"));
    stop = startLiveApprovals();
    await flush();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(getSettings).toHaveBeenCalledTimes(1);
  });

  it("counts down to the expiry and closes then", async () => {
    getSettings.mockResolvedValue({ ...settings, ask_before_agent_resume: false });
    stop = startLiveApprovals();
    render(request("q1", { expires_at: new Date(T0 + 5_000).toISOString() }));
    await flush();
    const timer = () => document.querySelector('[role="timer"]')!.textContent;
    expect(timer()).toBe("Closes in 5 seconds");
    await vi.advanceTimersByTimeAsync(4_000);
    flushSync();
    expect(timer()).toBe("Closes in 1 second");
    await vi.advanceTimersByTimeAsync(1_000);
    flushSync();
    expect(dialog()).toBeNull();
  });

  it("posts a notice for a new request only while the window is not in front", async () => {
    getSettings.mockResolvedValue({ ...settings, ask_before_agent_resume: false });
    livePrefs.set("notifications", true);
    const focus = vi.spyOn(document, "hasFocus").mockReturnValue(true);
    stop = startLiveApprovals();
    liveApprovals.list = [request("q1")];
    flushSync();
    expect(showNotice).not.toHaveBeenCalled();
    focus.mockReturnValue(false);
    liveApprovals.list = [request("q1"), request("q2", { title: "Behind" })];
    flushSync();
    expect(showNotice).toHaveBeenCalledExactlyOnceWith({
      title: "An agent wants to resume a session",
      body: "Behind",
      sessionId: "",
      tag: "approval:q2",
    });
    focus.mockRestore();
  });
});
