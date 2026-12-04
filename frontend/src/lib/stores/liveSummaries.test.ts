import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";

const { summarize, settings } = vi.hoisted(() => ({ summarize: vi.fn(), settings: vi.fn() }));

vi.mock("../api/generated/index", () => ({
  LiveService: { postApiV1LiveSummaries: summarize, getApiV1LiveSettings: settings },
}));

type Store = typeof import("./liveSummaries.svelte.js");
let store: Store["liveSummaries"];
let mod: Store;
// Imported again with the store, so instanceof checks see the same class.
let ApiError: typeof import("../api/runtime.js").ApiError;

const A = "0b6c3a52-1111-4222-8333-944455556601";
const B = "0b6c3a52-1111-4222-8333-944455556602";

function summary(basedOn: string) {
  return {
    text: "Cart page done",
    phase: "done" as const,
    based_on: basedOn,
    generated_at: basedOn,
  };
}

beforeEach(async () => {
  vi.useFakeTimers();
  vi.setSystemTime(new Date("2026-05-01T10:00:00Z"));
  vi.resetModules();
  summarize.mockReset();
  summarize.mockImplementation(async ({ ids }: { ids: string[] }) => ({
    summaries: Object.fromEntries(
      ids.map((id) => [id, { summary: summary("2026-05-01T10:00:00Z") }]),
    ),
  }));
  settings.mockReset();
  mod = await import("./liveSummaries.svelte.js");
  ({ ApiError } = await import("../api/runtime.js"));
  store = mod.liveSummaries;
});

afterEach(() => {
  store.stop();
  vi.useRealTimers();
});

async function flushBatch() {
  await vi.advanceTimersByTimeAsync(mod.SUMMARY_BATCH_MS);
}

describe("liveSummaries", () => {
  it("asks for the sessions that become due together in one request", async () => {
    store.watch([{ id: A, last_activity: "t1" }]);
    await vi.advanceTimersByTimeAsync(500);
    store.watch([
      { id: A, last_activity: "t1" },
      { id: B, last_activity: "t1" },
      // A session without a transcript yet has nothing to summarize.
      { id: "pid-77", last_activity: "t1" },
    ]);
    expect(summarize).not.toHaveBeenCalled();
    await flushBatch();
    expect(summarize).toHaveBeenCalledTimes(1);
    expect(summarize).toHaveBeenCalledWith({ ids: [A, B] });
    expect(store.summaries[A]?.text).toBe("Cart page done");
  });

  it("asks again only after the transcript changed and a minute passed", async () => {
    store.watch([{ id: A, last_activity: "t1" }]);
    await flushBatch();
    expect(summarize).toHaveBeenCalledTimes(1);

    // Unchanged: never again, however long it waits.
    await vi.advanceTimersByTimeAsync(5 * 60_000);
    store.watch([{ id: A, last_activity: "t1" }]);
    await flushBatch();
    expect(summarize).toHaveBeenCalledTimes(1);

    // Changed, but soon after the last request: still waits.
    summarize.mockClear();
    store.watch([{ id: B, last_activity: "t1" }]);
    await flushBatch();
    store.watch([{ id: B, last_activity: "t2" }]);
    await flushBatch();
    expect(summarize).toHaveBeenCalledTimes(1);

    await vi.advanceTimersByTimeAsync(mod.SUMMARY_MIN_INTERVAL_MS);
    store.watch([{ id: B, last_activity: "t2" }]);
    await flushBatch();
    expect(summarize).toHaveBeenCalledTimes(2);
    expect(summarize).toHaveBeenLastCalledWith({ ids: [B] });
  });

  it("keeps failures quiet and reads the settings again when summaries went off", async () => {
    summarize.mockRejectedValueOnce(new ApiError(409, "summaries are off", "summaries_off"));
    settings.mockResolvedValue({
      repo_roots: [],
      worktree_dir: "",
      default_terminal: "builtin",
      summaries: false,
      create_pr_prompt: "",
    });
    store.watch([{ id: A, last_activity: "t1" }]);
    await flushBatch();
    expect(store.summaries).toEqual({});
    expect(store.pending).toEqual({});
    expect(settings).toHaveBeenCalledTimes(1);
  });

  it("drops the queue when stopped", async () => {
    store.watch([{ id: A, last_activity: "t1" }]);
    store.stop();
    await flushBatch();
    expect(summarize).not.toHaveBeenCalled();
  });

  it("marks a summary older than the transcript's last change", () => {
    const s = summary("2026-05-01T10:00:00Z");
    expect(mod.summaryOutdated(s, "2026-05-01T10:05:00Z")).toBe(true);
    expect(mod.summaryOutdated(s, "2026-05-01T10:00:00Z")).toBe(false);
  });
});
