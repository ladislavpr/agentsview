import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import type { LiveSession, LiveSnapshot } from "../api/generated/index";

const getSessions = vi.hoisted(() => vi.fn());
const getEvents = vi.hoisted(() => vi.fn());

vi.mock("../api/generated/index", () => ({
  LiveService: { getApiV1LiveSessions: getSessions, getApiV1LiveEvents: getEvents },
}));

function session(id: string, status: LiveSession["status"] = "working"): LiveSession {
  return {
    id,
    pid: 100,
    cwd: "/work/app",
    project: "app",
    status,
    status_from_registry: false,
    preview: { assistant_is_newer: false, last_tools: [], message_count: 1 },
    pending_tool_use: false,
    stale: false,
    orphaned: false,
    terminal: { app: "iterm", app_name: "iTerm2" },
  };
}

function snapshot(...sessions: LiveSession[]): LiveSnapshot {
  return { scanned_at: "2026-12-03T10:00:00Z", sessions };
}

/** An SSE response whose events the test pushes. */
function eventStream() {
  let controller!: ReadableStreamDefaultController<Uint8Array>;
  const body = new ReadableStream<Uint8Array>({
    start(c) {
      controller = c;
    },
  });
  const encoder = new TextEncoder();
  return {
    response: new Response(body, { headers: { "Content-Type": "text/event-stream" } }),
    send(event: string, data: string) {
      controller.enqueue(encoder.encode(`event: ${event}\ndata: ${data}\n\n`));
    },
    close() {
      controller.close();
    },
  };
}

async function freshStore() {
  vi.resetModules();
  const mod = await import("./live.svelte.js");
  const { ApiError } = await import("../api/runtime.js");
  return { ...mod, ApiError };
}

const flush = () => vi.advanceTimersByTimeAsync(0);

describe("liveSessions", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    getSessions.mockReset();
    getEvents.mockReset();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("shows the snapshot, then follows the stream's session events", async () => {
    const { liveSessions } = await freshStore();
    const stream = eventStream();
    getSessions.mockResolvedValueOnce(snapshot(session("a", "working")));
    getEvents.mockResolvedValueOnce(stream.response);

    const release = liveSessions.retain();
    expect(liveSessions.loading).toBe(true);
    await flush();
    expect(liveSessions.loading).toBe(false);
    expect(liveSessions.sessions.map((s) => s.id)).toEqual(["a"]);

    stream.send("heartbeat", "2026-12-03T10:00:05Z");
    stream.send(
      "sessions",
      JSON.stringify(snapshot(session("a", "waiting"), session("b", "idle"))),
    );
    await flush();
    expect(liveSessions.byId.get("a")?.status).toBe("waiting");
    expect(liveSessions.byId.get("b")?.status).toBe("idle");
    release();
  });

  it("keeps the agent requests the stream lists, and drops them once nobody listens", async () => {
    const { liveSessions, LIVE_RELEASE_DELAY_MS } = await freshStore();
    const stream = eventStream();
    getSessions.mockResolvedValueOnce(snapshot(session("a")));
    getEvents.mockResolvedValueOnce(stream.response);
    const pending = {
      id: "q1",
      session_id: "0b6c3a52-1111-4222-8333-944455556666",
      title: "Fix the cart total",
      folder: "/work/shop",
      expires_at: "2026-12-03T10:01:00Z",
    };

    const release = liveSessions.retain();
    await flush();
    stream.send("approvals", JSON.stringify({ approvals: [pending] }));
    await flush();
    expect(liveSessions.approvals).toEqual([pending]);
    // A session update leaves the requests as they are.
    stream.send("sessions", JSON.stringify(snapshot(session("a", "idle"))));
    await flush();
    expect(liveSessions.approvals.map((a) => a.id)).toEqual(["q1"]);
    stream.send("approvals", JSON.stringify({ approvals: [] }));
    await flush();
    expect(liveSessions.approvals).toEqual([]);

    stream.send("approvals", JSON.stringify({ approvals: [pending] }));
    await flush();
    release();
    await vi.advanceTimersByTimeAsync(LIVE_RELEASE_DELAY_MS);
    expect(liveSessions.approvals).toEqual([]);
  });

  it("reconnects with a doubling delay and clears the error once a snapshot arrives", async () => {
    const { liveSessions, LIVE_RETRY_BASE_MS } = await freshStore();
    getSessions.mockRejectedValueOnce(new Error("connection refused"));
    getSessions.mockRejectedValueOnce(new Error("connection refused"));
    const stream = eventStream();
    getSessions.mockResolvedValueOnce(snapshot(session("a")));
    getEvents.mockResolvedValueOnce(stream.response);

    const release = liveSessions.retain();
    await flush();
    expect(liveSessions.error).toBe("connection refused");
    expect(getSessions).toHaveBeenCalledTimes(1);

    await vi.advanceTimersByTimeAsync(LIVE_RETRY_BASE_MS);
    expect(getSessions).toHaveBeenCalledTimes(2);

    // The second failure waits twice as long.
    await vi.advanceTimersByTimeAsync(LIVE_RETRY_BASE_MS);
    expect(getSessions).toHaveBeenCalledTimes(2);
    await vi.advanceTimersByTimeAsync(LIVE_RETRY_BASE_MS);
    expect(getSessions).toHaveBeenCalledTimes(3);
    expect(liveSessions.error).toBeNull();
    expect(liveSessions.sessions.map((s) => s.id)).toEqual(["a"]);
    release();
  });

  it("follows the stream again when the server closes it", async () => {
    const { liveSessions, LIVE_RETRY_BASE_MS } = await freshStore();
    const first = eventStream();
    const second = eventStream();
    getSessions.mockResolvedValue(snapshot(session("a")));
    getEvents.mockResolvedValueOnce(first.response).mockResolvedValueOnce(second.response);

    const release = liveSessions.retain();
    await flush();
    first.close();
    await flush();
    await vi.advanceTimersByTimeAsync(LIVE_RETRY_BASE_MS);
    expect(getEvents).toHaveBeenCalledTimes(2);

    second.send("sessions", JSON.stringify(snapshot(session("c", "idle"))));
    await flush();
    expect(liveSessions.sessions.map((s) => s.id)).toEqual(["c"]);
    release();
  });

  it("stops on 503 until retried", async () => {
    const { liveSessions, ApiError, LIVE_RETRY_MAX_MS } = await freshStore();
    getSessions.mockRejectedValueOnce(
      new ApiError(503, "live sessions are only available from a local daemon"),
    );

    const release = liveSessions.retain();
    await flush();
    expect(liveSessions.unavailable).toBe(true);
    expect(liveSessions.loading).toBe(false);
    await vi.advanceTimersByTimeAsync(LIVE_RETRY_MAX_MS * 2);
    expect(getSessions).toHaveBeenCalledTimes(1);
    expect(getEvents).not.toHaveBeenCalled();

    const stream = eventStream();
    getSessions.mockResolvedValueOnce(snapshot(session("a")));
    getEvents.mockResolvedValueOnce(stream.response);
    liveSessions.retry();
    await flush();
    expect(liveSessions.unavailable).toBe(false);
    expect(liveSessions.sessions.map((s) => s.id)).toEqual(["a"]);
    release();
  });

  it("shares one connection between users and closes it after the last leaves", async () => {
    const { liveSessions, LIVE_RELEASE_DELAY_MS } = await freshStore();
    const stream = eventStream();
    getSessions.mockResolvedValueOnce(snapshot(session("a")));
    getEvents.mockResolvedValueOnce(stream.response);

    const releasePage = liveSessions.retain();
    const releaseList = liveSessions.retain();
    await flush();
    releasePage();
    // A page switch hands over within the delay without reconnecting.
    await vi.advanceTimersByTimeAsync(LIVE_RELEASE_DELAY_MS / 2);
    releaseList();
    const releaseNext = liveSessions.retain();
    await vi.advanceTimersByTimeAsync(LIVE_RELEASE_DELAY_MS * 2);
    expect(getSessions).toHaveBeenCalledTimes(1);
    expect(getEvents).toHaveBeenCalledTimes(1);
    const signal = (getEvents.mock.calls[0]![0] as { signal: AbortSignal }).signal;
    expect(signal.aborted).toBe(false);

    releaseNext();
    await vi.advanceTimersByTimeAsync(LIVE_RELEASE_DELAY_MS);
    expect(signal.aborted).toBe(true);
    // Nothing keeps the list current now, so nobody may read it as live.
    expect(liveSessions.sessions).toEqual([]);
  });
});
