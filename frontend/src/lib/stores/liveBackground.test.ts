// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";

const getSessions = vi.hoisted(() => vi.fn());
const getEvents = vi.hoisted(() => vi.fn());

vi.mock("../api/generated/index", () => ({
  LiveService: { getApiV1LiveSessions: getSessions, getApiV1LiveEvents: getEvents },
}));

let hidden = false;

function setHidden(value: boolean) {
  hidden = value;
  document.dispatchEvent(new Event("visibilitychange"));
}

/** A stream that stays open and sends nothing. */
function quietStream() {
  return new Response(new ReadableStream<Uint8Array>(), {
    headers: { "Content-Type": "text/event-stream" },
  });
}

const signalOf = (call: number) =>
  (getEvents.mock.calls[call]![0] as { signal: AbortSignal }).signal;

async function freshStore() {
  vi.resetModules();
  return import("./live.svelte.js");
}

beforeEach(() => {
  vi.useFakeTimers();
  hidden = false;
  Object.defineProperty(document, "hidden", { configurable: true, get: () => hidden });
  getSessions.mockReset().mockResolvedValue({ scanned_at: "2026-12-03T10:00:00Z", sessions: [] });
  getEvents.mockReset().mockImplementation(async () => quietStream());
});

afterEach(() => {
  vi.useRealTimers();
});

describe("liveSessions in a hidden tab", () => {
  it("holds no stream for a page, but keeps one for a background user", async () => {
    const { liveSessions } = await freshStore();
    hidden = true;
    const releasePage = liveSessions.retain();
    await vi.advanceTimersByTimeAsync(0);
    expect(getEvents).not.toHaveBeenCalled();

    const releaseNotifier = liveSessions.retain({ background: true });
    await vi.advanceTimersByTimeAsync(0);
    expect(getEvents).toHaveBeenCalledTimes(1);

    // The tab hiding again (a visibility event) leaves the stream open.
    setHidden(true);
    expect(signalOf(0).aborted).toBe(false);

    // Without its background user, the hidden tab lets the stream go.
    releaseNotifier();
    expect(signalOf(0).aborted).toBe(true);

    // Shown again, the page's user follows the stream once more.
    setHidden(false);
    await vi.advanceTimersByTimeAsync(0);
    expect(getEvents).toHaveBeenCalledTimes(2);
    releasePage();
  });

  it("drops the stream when the tab hides with only a page user", async () => {
    const { liveSessions } = await freshStore();
    const release = liveSessions.retain();
    await vi.advanceTimersByTimeAsync(0);
    setHidden(true);
    expect(signalOf(0).aborted).toBe(true);
    release();
  });
});
