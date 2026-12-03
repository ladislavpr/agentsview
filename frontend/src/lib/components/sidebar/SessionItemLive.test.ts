// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import type { LiveSession } from "../../api/generated/index";

const getSessions = vi.hoisted(() => vi.fn());
const getEvents = vi.hoisted(() => vi.fn());

vi.mock("../../api/generated/index", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../api/generated/index")>()),
  LiveService: { getApiV1LiveSessions: getSessions, getApiV1LiveEvents: getEvents },
}));

function live(id: string, overrides: Partial<LiveSession>): LiveSession {
  return {
    id,
    pid: 1,
    cwd: "/w/app",
    project: "app",
    status: "working",
    status_from_registry: true,
    preview: { assistant_is_newer: false, last_tools: [], message_count: 1 },
    pending_tool_use: false,
    stale: false,
    orphaned: false,
    terminal: { app: "iterm", app_name: "iTerm2" },
    ...overrides,
  };
}

const row = {
  project: "app",
  machine: "local",
  agent: "claude",
  first_message: "Fix the login",
  // Long ago: the recency heuristic calls a session that is not running quiet.
  started_at: "2024-01-01T00:00:00Z",
  ended_at: "2024-01-01T00:01:00Z",
  created_at: "2024-01-01T00:00:00Z",
  message_count: 1,
  user_message_count: 1,
};

let teardown: (() => void) | undefined;

/** Mounts a sidebar row while the live index holds `running`. */
async function dotLabel(id: string, running: LiveSession[]): Promise<string | null> {
  vi.resetModules();
  getSessions.mockResolvedValueOnce({ scanned_at: "2026-12-03T10:00:00Z", sessions: running });
  getEvents.mockResolvedValueOnce(new Response(new ReadableStream<Uint8Array>()));
  const svelte = await import("svelte");
  const { liveSessions } = await import("../../stores/live.svelte.js");
  const { default: SessionItem } = await import("./SessionItem.svelte");
  const release = liveSessions.retain();
  await vi.advanceTimersByTimeAsync(0);
  const component = svelte.mount(SessionItem, {
    target: document.body,
    props: { session: { ...row, id } },
  });
  svelte.flushSync();
  teardown = () => {
    svelte.unmount(component);
    release();
    document.body.innerHTML = "";
  };
  return (
    document.querySelector(".kit-status-dot, .kit-status-bubble")?.getAttribute("aria-label") ??
    null
  );
}

beforeEach(() => {
  vi.useFakeTimers();
  getSessions.mockReset();
  getEvents.mockReset();
});

afterEach(() => {
  teardown?.();
  teardown = undefined;
  vi.useRealTimers();
});

describe("SessionItem status dot of a running session", () => {
  it("says what the running session does now", async () => {
    const label = await dotLabel("s1", [live("s1", { status: "waiting", pending_tool_use: true })]);
    expect(label).toBe("Running · waiting for approval");
  });

  it("tells a question apart from an approval", async () => {
    expect(await dotLabel("s1", [live("s1", { status: "waiting" })])).toBe(
      "Running · waiting for your reply",
    );
  });

  it("keeps the recency label for a session that is not running", async () => {
    const label = await dotLabel("s2", [live("s1", { status: "working" })]);
    expect(label).not.toContain("Running");
  });
});
