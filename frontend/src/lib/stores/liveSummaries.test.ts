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
  it("asks for each due session on its own, three at a time, and shows each as it lands", async () => {
    const C = "0b6c3a52-1111-4222-8333-944455556603";
    const D = "0b6c3a52-1111-4222-8333-944455556604";
    const answers = new Map<string, (value: unknown) => void>();
    summarize.mockImplementation(
      ({ ids }: { ids: string[] }) => new Promise((resolve) => answers.set(ids[0]!, resolve)),
    );
    store.watch([
      { id: A, last_activity: "t1" },
      { id: B, last_activity: "t1" },
      // A session without a transcript yet has nothing to summarize.
      { id: "pid-77", last_activity: "t1" },
      { id: C, last_activity: "t1" },
      { id: D, last_activity: "t1" },
    ]);
    expect(summarize).not.toHaveBeenCalled();
    await flushBatch();
    expect(summarize.mock.calls).toEqual([[{ ids: [A] }], [{ ids: [B] }], [{ ids: [C] }]]);
    expect(store.pending).toEqual({ [A]: true, [B]: true, [C]: true });

    answers.get(B)!({ summaries: { [B]: { summary: summary("2026-05-01T10:00:00Z") } } });
    await vi.advanceTimersByTimeAsync(0);
    // B's card shows its summary while A and C are still on their way, and
    // D takes B's place.
    expect(Object.keys(store.summaries)).toEqual([B]);
    expect(store.pending).toEqual({ [A]: true, [C]: true, [D]: true });
    expect(summarize).toHaveBeenLastCalledWith({ ids: [D] });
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

  it("asks for a session that changed too soon once its minute is up, without another snapshot", async () => {
    store.watch([{ id: A, last_activity: "t1" }]);
    await flushBatch(); // asked at 10:00:02
    await vi.advanceTimersByTimeAsync(10_000);
    // The transcript changed once and the session went quiet: no snapshot
    // follows this one.
    store.watch([{ id: A, last_activity: "t2" }]);
    await vi.advanceTimersByTimeAsync(45_000); // 10:00:57
    expect(summarize).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(5000 + mod.SUMMARY_BATCH_MS); // past 10:01:02 + batch
    expect(summarize).toHaveBeenCalledTimes(2);
    expect(summarize).toHaveBeenLastCalledWith({ ids: [A] });
  });

  it("asks for a failed summary again after the retry wait", async () => {
    summarize.mockRejectedValueOnce(new Error("network down"));
    summarize.mockResolvedValueOnce({ summaries: { [A]: { error: "model timed out" } } });
    store.watch([{ id: A, last_activity: "t1" }]);
    await flushBatch();
    expect(summarize).toHaveBeenCalledTimes(1);
    expect(store.summaries).toEqual({});

    // The transcript is unchanged, yet the failure is asked for again.
    await vi.advanceTimersByTimeAsync(mod.SUMMARY_RETRY_MS - 1000);
    expect(summarize).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1000 + mod.SUMMARY_BATCH_MS);
    expect(summarize).toHaveBeenCalledTimes(2);

    // A per-session error in the answer counts as a failure too.
    await vi.advanceTimersByTimeAsync(mod.SUMMARY_RETRY_MS + mod.SUMMARY_BATCH_MS);
    expect(summarize).toHaveBeenCalledTimes(3);
    expect(store.summaries[A]?.text).toBe("Cart page done");

    // Succeeded with the transcript unchanged: never again.
    await vi.advanceTimersByTimeAsync(10 * 60_000);
    expect(summarize).toHaveBeenCalledTimes(3);
  });

  it("keeps failures quiet and reads the settings again when summaries went off", async () => {
    summarize.mockRejectedValueOnce(new ApiError(409, "summaries are off", "summaries_off"));
    settings.mockResolvedValue({
      default_folder: "",
      ask_for_folder: true,
      worktree_dir: "",
      default_terminal: "builtin",
      summaries: false,
      create_pr_prompt: "",
      ask_before_agent_resume: true,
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

  it("asks for nothing it was waiting on once stopped", async () => {
    summarize.mockRejectedValueOnce(new Error("network down"));
    store.watch([
      { id: A, last_activity: "t1" },
      { id: B, last_activity: "t1" },
    ]);
    await flushBatch();
    await vi.advanceTimersByTimeAsync(10_000);
    // A failed and waits for its retry; B changed and waits for its minute.
    store.watch([
      { id: A, last_activity: "t1" },
      { id: B, last_activity: "t2" },
    ]);
    store.stop();
    await vi.advanceTimersByTimeAsync(10 * 60_000);
    expect(summarize).toHaveBeenCalledTimes(2);
  });

  it("summarizes the sessions the user asked for at once, and counts the failures", async () => {
    summarize.mockResolvedValueOnce({ summaries: { [A]: { error: "model timed out" } } });
    const done = store.summarizeNow([
      { id: A, last_activity: "t1" },
      { id: B, last_activity: "t1" },
      // Nothing to summarize without a transcript.
      { id: "pid-77", last_activity: "t1" },
    ]);
    expect(store.summarizing).toBe(2);
    await vi.advanceTimersByTimeAsync(0);
    expect(summarize.mock.calls).toEqual([
      [{ ids: [A], on_demand: true }],
      [{ ids: [B], on_demand: true }],
    ]);
    await expect(done).resolves.toBe(1);
    expect(store.summarizing).toBe(0);
    expect(Object.keys(store.summaries)).toEqual([B]);
  });

  it("keeps the summaries the user asked for when the timer's queue is dropped", async () => {
    const C = "0b6c3a52-1111-4222-8333-944455556603";
    const D = "0b6c3a52-1111-4222-8333-944455556604";
    const answers = new Map<string, (value: unknown) => void>();
    summarize.mockImplementation(
      ({ ids }: { ids: string[] }) => new Promise((resolve) => answers.set(ids[0]!, resolve)),
    );
    const done = store.summarizeNow([A, B, C, D].map((id) => ({ id, last_activity: "t1" })));
    // Three run at once; D waits. With summaries off, the page drops the
    // timer's queue on every snapshot.
    store.stop();
    for (const id of [A, B, C]) {
      answers.get(id)!({ summaries: { [id]: { summary: summary("2026-05-01T10:00:00Z") } } });
    }
    await vi.advanceTimersByTimeAsync(0);
    expect(summarize).toHaveBeenLastCalledWith({ ids: [D], on_demand: true });
    expect(store.summarizing).toBe(1);
    answers.get(D)!({ summaries: { [D]: { summary: summary("2026-05-01T10:00:00Z") } } });
    await expect(done).resolves.toBe(0);
  });

  it("waits for a summary already on its way instead of asking twice, and counts its failure", async () => {
    let fail!: (error: Error) => void;
    summarize.mockImplementationOnce(() => new Promise((_, reject) => (fail = reject)));
    store.watch([{ id: A, last_activity: "t1" }]);
    await flushBatch();
    const done = store.summarizeNow([{ id: A, last_activity: "t1" }]);
    expect(store.summarizing).toBe(1);
    fail(new Error("network down"));
    await expect(done).resolves.toBe(1);
    expect(store.summarizing).toBe(0);
    expect(summarize).toHaveBeenCalledTimes(1);
  });

  it("marks a summary older than the transcript's last change", () => {
    const s = summary("2026-05-01T10:00:00Z");
    expect(mod.summaryOutdated(s, "2026-05-01T10:05:00Z")).toBe(true);
    expect(mod.summaryOutdated(s, "2026-05-01T10:00:00Z")).toBe(false);
  });
});
