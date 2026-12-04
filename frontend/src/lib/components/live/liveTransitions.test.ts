import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import type { LiveSession } from "../../api/generated/index";
import { LiveTransitions } from "./liveTransitions.js";

function s(
  id: string,
  status: LiveSession["status"],
  overrides: Partial<LiveSession> = {},
): LiveSession {
  return {
    id,
    pid: 1,
    cwd: "/w",
    project: "w",
    status,
    status_from_registry: true,
    preview: { assistant_is_newer: false, last_tools: [], message_count: 1 },
    pending_tool_use: false,
    stale: false,
    orphaned: false,
    terminal: { app: "iterm", app_name: "iTerm2" },
    ...overrides,
  };
}

let alerts: string[];
let transitions: LiveTransitions;

beforeEach(() => {
  vi.useFakeTimers();
  alerts = [];
  transitions = new LiveTransitions((session, alert) => alerts.push(`${session.id} ${alert}`));
});

afterEach(() => {
  transitions.reset();
  vi.useRealTimers();
});

describe("LiveTransitions", () => {
  it("does not alert for sessions it sees for the first time", () => {
    transitions.update([s("a", "waiting", { pending_tool_use: true }), s("b", "errored")]);
    expect(alerts).toEqual([]);
  });

  it("alerts at once when a session starts waiting for approval or a reply", () => {
    transitions.update([s("a", "working"), s("b", "working")]);
    transitions.update([s("a", "waiting", { pending_tool_use: true }), s("b", "waiting")]);
    expect(alerts).toEqual(["a approval", "b reply"]);
  });

  it("alerts a question asked with a tool as a question, not an approval", () => {
    transitions.update([s("a", "working")]);
    transitions.update([
      s("a", "waiting", {
        pending_tool_use: true,
        preview: {
          assistant_is_newer: true,
          last_tools: [{ name: "AskUserQuestion", warnings: [] }],
          message_count: 1,
        },
      }),
    ]);
    expect(alerts).toEqual(["a question"]);
  });

  it("alerts at once when a session hits an error", () => {
    transitions.update([s("a", "idle")]);
    transitions.update([s("a", "errored")]);
    expect(alerts).toEqual(["a errored"]);
  });

  it("alerts a finished turn only after the session stays idle", async () => {
    transitions.update([s("a", "working")]);
    transitions.update([s("a", "idle")]);
    await vi.advanceTimersByTimeAsync(5999);
    expect(alerts).toEqual([]);
    await vi.advanceTimersByTimeAsync(1);
    expect(alerts).toEqual(["a finished-turn"]);
  });

  it("drops the finished turn when the session goes back to work", async () => {
    transitions.update([s("a", "working")]);
    transitions.update([s("a", "idle")]);
    await vi.advanceTimersByTimeAsync(3000);
    transitions.update([s("a", "working")]);
    await vi.advanceTimersByTimeAsync(10_000);
    expect(alerts).toEqual([]);
  });

  it("does not take idle after a prompt for a finished turn", async () => {
    transitions.update([s("a", "waiting")]);
    transitions.update([s("a", "idle")]);
    await vi.advanceTimersByTimeAsync(10_000);
    expect(alerts).toEqual([]);
  });

  it("waits for a status guessed from the transcript to hold", async () => {
    const guessed = { status_from_registry: false };
    transitions.update([s("a", "working", guessed), s("b", "working", guessed)]);
    transitions.update([s("a", "waiting", guessed), s("b", "waiting", guessed)]);
    await vi.advanceTimersByTimeAsync(2000);
    // b flickers back; a holds.
    transitions.update([s("a", "waiting", guessed), s("b", "working", guessed)]);
    expect(alerts).toEqual([]);
    await vi.advanceTimersByTimeAsync(2000);
    expect(alerts).toEqual(["a reply"]);
  });

  it("forgets a session that ended before its alert was due", async () => {
    transitions.update([s("a", "working")]);
    transitions.update([s("a", "idle")]);
    transitions.update([]);
    await vi.advanceTimersByTimeAsync(10_000);
    expect(alerts).toEqual([]);
    // Back again: seen for the first time, so no alert either.
    transitions.update([s("a", "waiting")]);
    expect(alerts).toEqual([]);
  });
});
