// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";

const raise = vi.hoisted(() => vi.fn());

vi.mock("../api/generated/index", () => ({
  LiveService: { postApiV1LiveSessionsByIdRaise: raise },
}));

async function freshControl() {
  vi.resetModules();
  return import("./liveControl.svelte.js");
}

let focused = true;

beforeEach(() => {
  vi.useFakeTimers();
  raise.mockReset().mockResolvedValue(undefined);
  focused = true;
  vi.spyOn(document, "hasFocus").mockImplementation(() => focused);
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.useRealTimers();
});

describe("liveControl raise on select", () => {
  it("raises only the selection that held for the delay", async () => {
    const { liveControl, LIVE_RAISE_DELAY_MS } = await freshControl();
    liveControl.select("a");
    await vi.advanceTimersByTimeAsync(LIVE_RAISE_DELAY_MS - 50);
    liveControl.select("b");
    await vi.advanceTimersByTimeAsync(LIVE_RAISE_DELAY_MS - 1);
    expect(raise).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1);
    expect(raise).toHaveBeenCalledExactlyOnceWith({ id: "b" });
  });

  it("raises nothing when the selection clears before the delay", async () => {
    const { liveControl, LIVE_RAISE_DELAY_MS } = await freshControl();
    liveControl.select("a");
    liveControl.select(null);
    await vi.advanceTimersByTimeAsync(LIVE_RAISE_DELAY_MS * 2);
    expect(raise).not.toHaveBeenCalled();
  });

  it("raises nothing while another window has the keyboard", async () => {
    const { liveControl, LIVE_RAISE_DELAY_MS } = await freshControl();
    focused = false;
    liveControl.select("a");
    await vi.advanceTimersByTimeAsync(LIVE_RAISE_DELAY_MS);
    expect(raise).not.toHaveBeenCalled();
  });

  it("does not raise again for the selection it already has", async () => {
    const { liveControl, LIVE_RAISE_DELAY_MS } = await freshControl();
    liveControl.select("a");
    await vi.advanceTimersByTimeAsync(LIVE_RAISE_DELAY_MS);
    liveControl.select("a");
    await vi.advanceTimersByTimeAsync(LIVE_RAISE_DELAY_MS);
    expect(raise).toHaveBeenCalledTimes(1);
  });

  it("sends one raise at a time and skips to the newest selection", async () => {
    const { liveControl, LIVE_RAISE_DELAY_MS } = await freshControl();
    let finishFirst!: () => void;
    raise.mockImplementationOnce(() => new Promise<void>((resolve) => (finishFirst = resolve)));

    liveControl.select("a");
    await vi.advanceTimersByTimeAsync(LIVE_RAISE_DELAY_MS);
    liveControl.select("b");
    await vi.advanceTimersByTimeAsync(LIVE_RAISE_DELAY_MS);
    liveControl.select("c");
    await vi.advanceTimersByTimeAsync(LIVE_RAISE_DELAY_MS);
    // "a" is still on its way: neither "b" nor "c" has been sent.
    expect(raise.mock.calls).toEqual([[{ id: "a" }]]);

    finishFirst();
    await vi.advanceTimersByTimeAsync(0);
    expect(raise.mock.calls).toEqual([[{ id: "a" }], [{ id: "c" }]]);
  });

  it("keeps raising after a raise fails", async () => {
    const { liveControl, LIVE_RAISE_DELAY_MS } = await freshControl();
    raise.mockRejectedValueOnce(new Error("409"));
    liveControl.select("a");
    await vi.advanceTimersByTimeAsync(LIVE_RAISE_DELAY_MS);
    liveControl.select("b");
    await vi.advanceTimersByTimeAsync(LIVE_RAISE_DELAY_MS);
    expect(raise.mock.calls).toEqual([[{ id: "a" }], [{ id: "b" }]]);
  });
});

describe("liveActionError", () => {
  it("explains a server that cannot drive terminals", async () => {
    const { liveActionError } = await freshControl();
    const { ApiError } = await import("../api/runtime.js");
    expect(liveActionError("focus", new ApiError(503, "Service Unavailable"))).toBe(
      "This server cannot control terminals on this machine.",
    );
  });

  it("says typing into a session works only on this computer when the server answers 403", async () => {
    const { liveActionError } = await freshControl();
    const { ApiError } = await import("../api/runtime.js");
    expect(
      liveActionError("reply", new ApiError(403, "only available to this machine's own app")),
    ).toBe(
      "This is only available on this computer: open agentsview at localhost on the machine it runs on.",
    );
  });
});
