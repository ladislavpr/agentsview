// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { flushSync, mount, unmount } from "svelte";
import type { LiveSession } from "../../api/generated/index";
import { ApiError } from "../../api/runtime.js";
import { LIVE_RELEASE_DELAY_MS } from "../../stores/live.svelte.js";
import LivePage from "./LivePage.svelte";

const getSessions = vi.hoisted(() => vi.fn());
const getEvents = vi.hoisted(() => vi.fn());

vi.mock("../../api/generated/index", () => ({
  LiveService: { getApiV1LiveSessions: getSessions, getApiV1LiveEvents: getEvents },
}));

let component: ReturnType<typeof mount> | undefined;

function session(id: string, cwd: string, overrides: Partial<LiveSession> = {}): LiveSession {
  return {
    id,
    pid: Number(id.replace(/\D/g, "")) || 1,
    cwd,
    project: cwd.split("/").pop()!,
    status: "working",
    status_from_registry: false,
    title: `Task ${id}`,
    preview: { assistant_is_newer: false, last_tools: [], message_count: 1 },
    pending_tool_use: false,
    stale: false,
    orphaned: false,
    terminal: { app: "iterm", app_name: "iTerm2" },
    ...overrides,
  };
}

/** A stream that stays open and sends nothing. */
function quietStream() {
  return new Response(new ReadableStream<Uint8Array>(), {
    headers: { "Content-Type": "text/event-stream" },
  });
}

async function renderPage() {
  component = mount(LivePage, { target: document.body });
  await vi.advanceTimersByTimeAsync(0);
  flushSync();
}

const text = () => document.body.textContent ?? "";
const titles = () =>
  [...document.querySelectorAll(".live-card__title")].map((el) => el.textContent);

describe("LivePage", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    getSessions.mockReset();
    getEvents.mockReset();
    getEvents.mockImplementation(async () => quietStream());
  });

  afterEach(async () => {
    if (component) unmount(component);
    component = undefined;
    // Let the store close its connection and forget its sessions.
    await vi.advanceTimersByTimeAsync(LIVE_RELEASE_DELAY_MS);
    document.body.innerHTML = "";
    localStorage.clear();
    vi.useRealTimers();
  });

  it("explains that a server without live sessions cannot show them", async () => {
    getSessions.mockRejectedValueOnce(new ApiError(503, "unavailable"));
    await renderPage();
    expect(text()).toContain("Live sessions are not available here");
    expect(document.querySelector(".load-error")).toBeNull();
  });

  it("shows the failure with Retry when nothing has loaded", async () => {
    getSessions.mockRejectedValue(new Error("connection refused"));
    await renderPage();
    expect(document.querySelector(".load-error")!.textContent).toContain("connection refused");
  });

  it("says so when no session runs", async () => {
    getSessions.mockResolvedValueOnce({ scanned_at: "2026-12-03T10:00:00Z", sessions: [] });
    await renderPage();
    expect(text()).toContain("No running sessions");
  });

  it("groups cards by project and counts sessions by status", async () => {
    getSessions.mockResolvedValueOnce({
      scanned_at: "2026-12-03T10:00:00Z",
      sessions: [
        session("s1", "/w/api", { status: "waiting" }),
        session("s2", "/w/web"),
        session("s3", "/w/api"),
      ],
    });
    await renderPage();
    const headings = [...document.querySelectorAll(".live-group__heading")].map((h) =>
      h.textContent!.replace(/\s+/g, " ").trim(),
    );
    expect(headings).toEqual(["api 2 sessions", "web"]);
    expect(titles()).toEqual(["Task s1", "Task s3", "Task s2"]);
    const counts = [...document.querySelectorAll(".live-count")].map((c) => c.textContent!.trim());
    expect(counts).toEqual(["2 working", "1 waiting"]);
  });

  it("hides stale sessions with the switch and remembers it", async () => {
    getSessions.mockResolvedValue({
      scanned_at: "2026-12-03T10:00:00Z",
      sessions: [session("s1", "/w/api"), session("s2", "/w/old", { stale: true, status: "idle" })],
    });
    await renderPage();
    expect(titles()).toEqual(["Task s1", "Task s2"]);
    const toggle = document.querySelector<HTMLInputElement>('input[type="checkbox"]')!;
    toggle.click();
    flushSync();
    expect(titles()).toEqual(["Task s1"]);

    unmount(component!);
    await vi.advanceTimersByTimeAsync(LIVE_RELEASE_DELAY_MS);
    component = undefined;
    // Let the store close its connection and forget its sessions.
    await vi.advanceTimersByTimeAsync(LIVE_RELEASE_DELAY_MS);
    await renderPage();
    expect(titles()).toEqual(["Task s1"]);
  });

  it("switches to the list view", async () => {
    getSessions.mockResolvedValueOnce({
      scanned_at: "2026-12-03T10:00:00Z",
      sessions: [session("s1", "/w/api")],
    });
    await renderPage();
    const list = [...document.querySelectorAll<HTMLButtonElement>("button")].find(
      (b) => b.getAttribute("aria-label") === "List" || b.textContent?.trim() === "List",
    )!;
    list.click();
    flushSync();
    expect(document.querySelector(".live-row")).not.toBeNull();
    expect(document.querySelector(".live-card")).toBeNull();
  });
});
