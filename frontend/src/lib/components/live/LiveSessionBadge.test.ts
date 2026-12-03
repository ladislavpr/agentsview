// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { flushSync, mount, unmount } from "svelte";
import type { LiveSession } from "../../api/generated/index";
import { LIVE_RELEASE_DELAY_MS, liveSessions } from "../../stores/live.svelte.js";
import LiveSessionBadge from "./LiveSessionBadge.svelte";

const getSessions = vi.hoisted(() => vi.fn());
const getEvents = vi.hoisted(() => vi.fn());

vi.mock("../../api/generated/index", () => ({
  LiveService: { getApiV1LiveSessions: getSessions, getApiV1LiveEvents: getEvents },
}));

const running: LiveSession = {
  id: "running-1",
  pid: 7,
  cwd: "/w/app",
  project: "app",
  status: "waiting",
  status_from_registry: true,
  preview: { assistant_is_newer: false, last_tools: [], message_count: 2 },
  pending_tool_use: true,
  stale: false,
  orphaned: false,
  terminal: { app: "kitty", app_name: "kitty", tmux: { session: "main", window: 1, pane: 0 } },
};

let component: ReturnType<typeof mount> | undefined;
let release: (() => void) | undefined;

describe("LiveSessionBadge", () => {
  beforeEach(async () => {
    vi.useFakeTimers();
    getSessions.mockResolvedValueOnce({ scanned_at: "2026-12-03T10:00:00Z", sessions: [running] });
    getEvents.mockResolvedValueOnce(new Response(new ReadableStream<Uint8Array>()));
    release = liveSessions.retain();
    await vi.advanceTimersByTimeAsync(0);
  });

  afterEach(async () => {
    if (component) unmount(component);
    component = undefined;
    release?.();
    await vi.advanceTimersByTimeAsync(LIVE_RELEASE_DELAY_MS);
    document.body.innerHTML = "";
    vi.useRealTimers();
  });

  it("shows a running session's live status and where it runs", () => {
    component = mount(LiveSessionBadge, {
      target: document.body,
      props: { sessionId: "running-1" },
    });
    flushSync();
    const badge = document.querySelector<HTMLElement>(".live-session-badge")!;
    expect(badge.textContent!.trim()).toBe("Waiting");
    expect(badge.title).toBe("Running now in kitty · tmux main:1.0");
  });

  it("renders nothing for a session that is not running", () => {
    component = mount(LiveSessionBadge, {
      target: document.body,
      props: { sessionId: "archived" },
    });
    flushSync();
    expect(document.querySelector(".live-session-badge")).toBeNull();
  });
});
