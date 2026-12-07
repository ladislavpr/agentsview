// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { flushSync, mount, unmount } from "svelte";
import type { LiveSession } from "../../api/generated/index";
import { ApiError } from "../../api/runtime.js";
import { LIVE_RELEASE_DELAY_MS, liveSessions } from "../../stores/live.svelte.js";
import { liveControl } from "../../stores/liveControl.svelte.js";
import { liveFilters } from "../../stores/liveFilters.svelte.js";
import { livePrefs } from "../../stores/livePrefs.svelte.js";
import { liveServerSettings } from "../../stores/liveServerSettings.svelte.js";
import LivePage from "./LivePage.svelte";

const getSessions = vi.hoisted(() => vi.fn());
const getEvents = vi.hoisted(() => vi.fn());
const lifecycleApi = vi.hoisted(() => ({
  settings: vi.fn(),
  folders: vi.fn(),
  create: vi.fn(),
  summaries: vi.fn(),
}));

const flash = vi.hoisted(() => vi.fn());

vi.mock("@kenn-io/kit-ui", async (original) => ({
  ...(await original<typeof import("@kenn-io/kit-ui")>()),
  showFlash: flash,
}));

vi.mock("../../api/generated/index", () => ({
  LiveService: {
    getApiV1LiveSessions: getSessions,
    getApiV1LiveEvents: getEvents,
    getApiV1LiveSettings: lifecycleApi.settings,
    getApiV1LiveFolders: lifecycleApi.folders,
    postApiV1LiveSessions: lifecycleApi.create,
    postApiV1LiveSummaries: lifecycleApi.summaries,
  },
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
    for (const fn of Object.values(lifecycleApi)) fn.mockReset();
    lifecycleApi.settings.mockRejectedValue(new Error("no settings here"));
    lifecycleApi.folders.mockResolvedValue({ folders: [] });
    liveServerSettings.current = null;
  });

  afterEach(async () => {
    if (component) unmount(component);
    component = undefined;
    // Let the store close its connection and forget its sessions.
    await vi.advanceTimersByTimeAsync(LIVE_RELEASE_DELAY_MS);
    document.body.innerHTML = "";
    // The preferences and the selection outlive a page: reset them.
    livePrefs.set("showHints", true);
    liveControl.select(null);
    liveFilters.clear();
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

  it("shows only the sessions of a status while its count is pressed", async () => {
    getSessions.mockResolvedValue({
      scanned_at: "2026-12-03T10:00:00Z",
      sessions: [session("s1", "/w/api", { status: "waiting" }), session("s2", "/w/web")],
    });
    await renderPage();
    const waiting = document.querySelector<HTMLButtonElement>(
      '.live-count[data-status="waiting"]',
    )!;
    waiting.click();
    flushSync();
    expect(titles()).toEqual(["Task s1"]);
    expect(waiting.getAttribute("aria-pressed")).toBe("true");
    // The counts still count every session.
    expect(document.querySelector('.live-count[data-status="working"]')!.textContent).toContain(
      "1 working",
    );

    waiting.click();
    flushSync();
    expect(titles()).toEqual(["Task s1", "Task s2"]);
  });

  it("filters by terminal and project from the filter menu, and by the search", async () => {
    const builtin = { app: "builtin", app_name: "Built-in terminal", id: "T1" };
    getSessions.mockResolvedValue({
      scanned_at: "2026-12-03T10:00:00Z",
      sessions: [
        session("s1", "/w/api"),
        session("s2", "/w/web", { terminal: builtin }),
        session("s3", "/w/api", { terminal: builtin }),
      ],
    });
    await renderPage();
    document.querySelector<HTMLButtonElement>('button[aria-label="Filter"]')!.click();
    flushSync();
    const item = (label: string) =>
      [...document.querySelectorAll<HTMLButtonElement>(".kit-filter-dropdown__item")].find(
        (el) => el.querySelector(".kit-filter-dropdown__label")!.textContent === label,
      )!;
    expect(item("Built-in terminal").textContent).toContain("2");

    item("Built-in terminal").click();
    flushSync();
    expect(titles()).toEqual(["Task s3", "Task s2"]);

    item("web").click();
    flushSync();
    expect(titles()).toEqual(["Task s2"]);

    liveFilters.clearMenu();
    const search = document.querySelector<HTMLInputElement>(
      'input[aria-label="Filter sessions by title, project, branch or folder"]',
    )!;
    search.value = "task s3";
    search.dispatchEvent(new Event("input", { bubbles: true }));
    flushSync();
    expect(titles()).toEqual(["Task s3"]);
  });

  it("keeps a pressed status after its last session left it, so it can be released", async () => {
    getSessions.mockResolvedValueOnce({
      scanned_at: "2026-12-03T10:00:00Z",
      sessions: [session("s1", "/w/api", { status: "waiting" }), session("s2", "/w/web")],
    });
    await renderPage();
    document.querySelector<HTMLButtonElement>('.live-count[data-status="waiting"]')!.click();
    flushSync();
    liveSessions.sessions = [session("s1", "/w/api"), session("s2", "/w/web")];
    flushSync();
    const waiting = document.querySelector<HTMLButtonElement>(
      '.live-count[data-status="waiting"]',
    )!;
    expect(waiting.textContent).toContain("0 waiting");
    expect(titles()).toEqual([]);
    waiting.click();
    flushSync();
    expect(titles()).toEqual(["Task s1", "Task s2"]);
  });

  it("counts only the sessions the page can show, and offers the hidden stale ones when nothing matches", async () => {
    getSessions.mockResolvedValue({
      scanned_at: "2026-12-03T10:00:00Z",
      sessions: [session("s1", "/w/api"), session("s2", "/w/old", { stale: true, status: "idle" })],
    });
    await renderPage();
    document.querySelector<HTMLInputElement>('input[type="checkbox"]')!.click();
    flushSync();
    expect(document.querySelector('.live-count[data-status="idle"]')).toBeNull();

    liveFilters.query = "old";
    flushSync();
    expect(text()).toContain("No session matches");
    [...document.querySelectorAll<HTMLButtonElement>("button")]
      .find((b) => b.textContent!.trim() === "Show stale sessions")!
      .click();
    flushSync();
    expect(titles()).toEqual(["Task s2"]);
  });

  it("says when no session matches the filters and clears them", async () => {
    getSessions.mockResolvedValue({
      scanned_at: "2026-12-03T10:00:00Z",
      sessions: [session("s1", "/w/api")],
    });
    await renderPage();
    liveFilters.query = "nothing like it";
    flushSync();
    expect(titles()).toEqual([]);
    expect(text()).toContain("No session matches");
    [...document.querySelectorAll<HTMLButtonElement>("button")]
      .find((b) => b.textContent!.trim() === "Clear filters")!
      .click();
    flushSync();
    expect(titles()).toEqual(["Task s1"]);
    expect(liveFilters.query).toBe("");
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

  it("selects cards with the number keys in the order they are drawn", async () => {
    getSessions.mockResolvedValueOnce({
      scanned_at: "2026-12-03T10:00:00Z",
      sessions: [
        session("s1", "/w/web"),
        session("s2", "/w/api", { status: "waiting", pending_tool_use: true }),
        session("s3", "/w/api"),
      ],
    });
    await renderPage();
    // The api group (two sessions) comes first.
    expect(titles()).toEqual(["Task s2", "Task s3", "Task s1"]);
    const keys = [...document.querySelectorAll(".live-card__key")].map((k) => k.textContent);
    expect(keys).toEqual(["1", "2", "3"]);

    document.body.dispatchEvent(new KeyboardEvent("keydown", { key: "1", bubbles: true }));
    flushSync();
    const current = document.querySelector('[aria-current="true"]');
    expect(current?.getAttribute("data-live-session")).toBe("s2");
    const hints = document.querySelector(".live-hints")!.textContent!;
    expect(hints).toContain("approve");
    expect(hints).toContain("reject");

    document.body.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    flushSync();
    expect(document.querySelector('[aria-current="true"]')).toBeNull();
  });

  it("hides the keyboard hints for good", async () => {
    getSessions.mockResolvedValue({
      scanned_at: "2026-12-03T10:00:00Z",
      sessions: [session("s1", "/w/api")],
    });
    await renderPage();
    document
      .querySelector<HTMLButtonElement>('button[aria-label="Hide keyboard shortcuts"]')!
      .click();
    flushSync();
    expect(document.querySelector(".live-hints")).toBeNull();
    expect(document.querySelector(".live-card__key")).toBeNull();
    const stored = JSON.parse(localStorage.getItem("agentsview-live-prefs")!) as {
      showHints: boolean;
    };
    expect(stored.showHints).toBe(false);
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

  it("summarizes the shown sessions on Summarize, with automatic summaries off, and says what failed", async () => {
    const id = "0b6c3a52-1111-4222-8333-944455556601";
    const other = "0b6c3a52-1111-4222-8333-944455556602";
    getSessions.mockResolvedValue({
      scanned_at: "2026-12-03T10:00:00Z",
      sessions: [session(id, "/w/api"), session(other, "/w/api"), session("pid-7", "/w/web")],
    });
    lifecycleApi.summaries.mockImplementation(async ({ ids }: { ids: string[] }) =>
      ids[0] === id
        ? {
            summaries: {
              [id]: {
                summary: {
                  text: "Cart page done",
                  phase: "done",
                  based_on: "2026-12-03T10:00:00Z",
                  generated_at: "2026-12-03T10:00:00Z",
                },
              },
            },
          }
        : { summaries: { [other]: { error: "model timed out" } } },
    );
    await renderPage();
    const button = [...document.querySelectorAll<HTMLButtonElement>("button")].find(
      (b) => b.textContent?.trim() === "Summarize",
    )!;
    button.click();
    await vi.advanceTimersByTimeAsync(0);
    flushSync();
    expect(lifecycleApi.summaries.mock.calls).toEqual([
      [{ ids: [id], on_demand: true }],
      [{ ids: [other], on_demand: true }],
    ]);
    expect(text()).toContain("Cart page done");
    expect(flash).toHaveBeenCalledWith("1 summary could not be made", { tone: "danger" });
  });

  describe("New session", () => {
    const settings = (patch: Record<string, unknown>) => ({
      default_folder: "/work/shop",
      ask_for_folder: false,
      worktree_dir: "",
      default_terminal: "iterm",
      summaries: false,
      create_pr_prompt: "",
      ask_before_agent_resume: true,
      ...patch,
    });

    async function renderEmpty() {
      getSessions.mockResolvedValue({ scanned_at: "2026-12-03T10:00:00Z", sessions: [] });
      await renderPage();
    }

    function newSessionButton(): HTMLButtonElement {
      return [...document.querySelectorAll<HTMLButtonElement>(".live-new-split button")].find((b) =>
        b.textContent!.includes("New session"),
      )!;
    }

    function optionsButton(): HTMLButtonElement {
      return document.querySelector<HTMLButtonElement>(
        '.live-new-split button[aria-label="New session in another folder, or with a branch or terminal"]',
      )!;
    }

    const dialog = () => document.querySelector('[data-testid="live-new-session"]');

    it("starts in the default folder right away when the settings say not to ask", async () => {
      lifecycleApi.settings.mockResolvedValue(settings({}));
      lifecycleApi.create.mockResolvedValue({
        path: "/work/shop",
        worktree_created: false,
        tmux_window: false,
      });
      await renderEmpty();
      newSessionButton().click();
      await vi.advanceTimersByTimeAsync(0);
      flushSync();
      expect(lifecycleApi.create).toHaveBeenCalledExactlyOnceWith({
        folder: "/work/shop",
        terminal: "iterm",
      });
      expect(dialog()).toBeNull();
    });

    it("asks for the folder when the settings say so", async () => {
      lifecycleApi.settings.mockResolvedValue(settings({ ask_for_folder: true }));
      await renderEmpty();
      newSessionButton().click();
      await vi.advanceTimersByTimeAsync(0);
      flushSync();
      expect(dialog()).not.toBeNull();
      expect(lifecycleApi.create).not.toHaveBeenCalled();
    });

    it("asks, with the advanced options open, from the button next to it", async () => {
      lifecycleApi.settings.mockResolvedValue(settings({}));
      await renderEmpty();
      optionsButton().click();
      await vi.advanceTimersByTimeAsync(0);
      flushSync();
      expect(dialog()).not.toBeNull();
      expect(document.querySelector<HTMLDetailsElement>('[role="dialog"] details')!.open).toBe(
        true,
      );
      expect(lifecycleApi.create).not.toHaveBeenCalled();
    });

    it("asks for another folder when the default one can't be started in", async () => {
      lifecycleApi.settings.mockResolvedValue(settings({}));
      lifecycleApi.create.mockRejectedValue(new ApiError(400, "the folder does not exist"));
      await renderEmpty();
      flash.mockClear();
      newSessionButton().click();
      await vi.advanceTimersByTimeAsync(0);
      flushSync();
      expect(lifecycleApi.create).toHaveBeenCalledOnce();
      expect(flash).toHaveBeenCalledExactlyOnceWith(
        expect.stringContaining("the folder does not exist"),
        { tone: "danger" },
      );
      expect(dialog()).not.toBeNull();
      // Not the folder that just failed, again.
      expect(dialog()!.textContent).not.toContain("/work/shop");
    });

    it("offers the default folder again when the start failed for another reason", async () => {
      lifecycleApi.settings.mockResolvedValue(settings({}));
      lifecycleApi.create.mockRejectedValue(new ApiError(409, "the terminal app is busy"));
      await renderEmpty();
      newSessionButton().click();
      await vi.advanceTimersByTimeAsync(0);
      flushSync();
      expect(lifecycleApi.create).toHaveBeenCalledOnce();
      expect(dialog()!.textContent).toContain("/work/shop");
    });

    it("starts one session when pressed twice before the settings load", async () => {
      let answer!: (s: unknown) => void;
      lifecycleApi.settings.mockReturnValue(new Promise((resolve) => (answer = resolve)));
      lifecycleApi.create.mockResolvedValue({
        path: "/work/shop",
        worktree_created: false,
        tmux_window: false,
      });
      await renderEmpty();
      newSessionButton().click();
      newSessionButton().click();
      answer(settings({}));
      await vi.advanceTimersByTimeAsync(0);
      flushSync();
      expect(lifecycleApi.create).toHaveBeenCalledOnce();
    });
  });
});
