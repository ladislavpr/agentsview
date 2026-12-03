import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import type { LiveSession } from "../api/generated/index";

const getSessions = vi.hoisted(() => vi.fn());
const getEvents = vi.hoisted(() => vi.fn());

vi.mock("../api/generated/index", () => ({
  LiveService: { getApiV1LiveSessions: getSessions, getApiV1LiveEvents: getEvents },
}));

function live(id: string, status: LiveSession["status"]): LiveSession {
  return {
    id,
    pid: 1,
    cwd: "/w/app",
    project: "app",
    status,
    status_from_registry: true,
    preview: { assistant_is_newer: false, last_tools: [], message_count: 1 },
    pending_tool_use: false,
    stale: false,
    orphaned: false,
    terminal: { app: "iterm", app_name: "iTerm2" },
  };
}

// Two hours old and cleanly ended: the recency heuristic calls it quiet.
const OLD = {
  ended_at: "2026-12-03T08:00:00Z",
  started_at: "2026-12-03T07:00:00Z",
  termination_status: null,
};

async function withLive(sessions: LiveSession[]) {
  vi.resetModules();
  getSessions.mockResolvedValueOnce({ scanned_at: "2026-12-03T10:00:00Z", sessions });
  getEvents.mockResolvedValueOnce(new Response(new ReadableStream<Uint8Array>()));
  const { liveSessions } = await import("./live.svelte.js");
  const { getSessionStatus } = await import("./sessionStatus.svelte.js");
  const release = liveSessions.retain();
  await vi.advanceTimersByTimeAsync(0);
  return { getSessionStatus, release };
}

describe("getSessionStatus with the live index", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-12-03T10:00:00Z"));
    getSessions.mockReset();
    getEvents.mockReset();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it.each([
    ["working", "working"],
    ["waiting", "waiting"],
    ["idle", "idle"],
    ["errored", "unclean"],
  ] as const)("shows a running %s session as %s whatever its age", async (status, expected) => {
    const { getSessionStatus, release } = await withLive([live("run-1", status)]);
    expect(getSessionStatus({ id: "run-1", ...OLD })).toBe(expected);
    release();
  });

  it("keeps the heuristic for sessions that are not running", async () => {
    const { getSessionStatus, release } = await withLive([live("run-1", "working")]);
    expect(getSessionStatus({ id: "archived", ...OLD })).toBe("quiet");
    expect(
      getSessionStatus({ id: "fresh", ended_at: "2026-12-03T09:59:30Z", termination_status: null }),
    ).toBe("working");
    release();
  });

  it("overrides a fresh-looking transcript with the live status", async () => {
    const { getSessionStatus, release } = await withLive([live("run-1", "idle")]);
    expect(
      getSessionStatus({ id: "run-1", ended_at: "2026-12-03T09:59:50Z", termination_status: null }),
    ).toBe("idle");
    release();
  });

  it("takes a group's status from its running member", async () => {
    const { getSessionStatus, release } = await withLive([live("newest", "waiting")]);
    const root = { id: "root", ...OLD };
    expect(getSessionStatus(root, [root, { id: "newest", ...OLD }])).toBe("waiting");
    release();
  });
});
