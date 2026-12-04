// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { flushSync, mount, tick, unmount } from "svelte";
import type { LiveImportResponse, LivelivecfgSettings } from "../../api/generated/index";
import { ApiError } from "../../api/runtime.js";

const { getSettings, putSettings, previewImport, runImport } = vi.hoisted(() => ({
  getSettings: vi.fn(),
  putSettings: vi.fn<(body: LivelivecfgSettings) => Promise<LivelivecfgSettings>>(),
  previewImport: vi.fn(),
  runImport: vi.fn(),
}));

vi.mock("../../api/generated/index", () => ({
  LiveService: {
    getApiV1LiveSettings: getSettings,
    putApiV1LiveSettings: putSettings,
    getApiV1LiveImportLegacy: previewImport,
    postApiV1LiveImportLegacy: runImport,
  },
}));

const { default: LiveServerSettings } = await import("./LiveServerSettings.svelte");
const { liveServerSettings, normalizeSettings, validFolder } =
  await import("../../stores/liveServerSettings.svelte.js");
const { livePrefs, LIVE_PREFS_KEY } = await import("../../stores/livePrefs.svelte.js");

const stored: LivelivecfgSettings = {
  repo_roots: ["~/Projects"],
  worktree_dir: "",
  default_terminal: "builtin",
  summaries: false,
  create_pr_prompt: "",
  ask_before_agent_resume: true,
};

const nothingToImport: LiveImportResponse = {
  available: false,
  imported: { settings: [], titles: 0 },
  skipped: [],
  browser_prefs: {},
};

let component: ReturnType<typeof mount> | undefined;

beforeEach(() => {
  getSettings.mockReset();
  putSettings.mockReset();
  previewImport.mockReset();
  runImport.mockReset();
  // No earlier app on this machine unless a test says so.
  previewImport.mockResolvedValue(nothingToImport);
  liveServerSettings.current = null;
  liveServerSettings.unavailable = false;
  liveServerSettings.error = null;
});

afterEach(() => {
  if (component) unmount(component);
  component = undefined;
  document.body.innerHTML = "";
});

async function settle() {
  for (let i = 0; i < 4; i++) {
    await Promise.resolve();
    await tick();
  }
  flushSync();
}

async function render() {
  component = mount(LiveServerSettings, { target: document.body });
  await settle();
}

function rootInputs(): HTMLInputElement[] {
  return [...document.querySelectorAll<HTMLInputElement>(".live-server__root input")];
}

function rootInput(index: number): HTMLInputElement {
  const found = rootInputs()[index];
  if (!found) throw new Error(`no folder input ${index}`);
  return found;
}

function type(el: HTMLInputElement, value: string) {
  el.value = value;
  el.dispatchEvent(new Event("input", { bubbles: true }));
  flushSync();
}

function button(text: string): HTMLButtonElement {
  return [...document.querySelectorAll<HTMLButtonElement>(".live-server button")].find(
    (b) => b.textContent!.trim() === text,
  )!;
}

describe("validFolder", () => {
  it("takes absolute folders and ones under the home folder", () => {
    expect(validFolder("/srv/repos")).toBe(true);
    expect(validFolder("~")).toBe(true);
    expect(validFolder("~/Projects")).toBe(true);
    expect(validFolder("C:\\repos")).toBe(true);
    expect(validFolder("Projects")).toBe(false);
    expect(validFolder("~other/Projects")).toBe(false);
    expect(validFolder("/srv/re\npos")).toBe(false);
  });

  it("trims the settings and drops empty or repeated folders", () => {
    expect(
      normalizeSettings({
        ...stored,
        repo_roots: [" ~/Projects ", "", "~/Projects", "/srv"],
        worktree_dir: " ~/wt ",
        create_pr_prompt: " /create-pr ",
      }),
    ).toEqual({
      ...stored,
      repo_roots: ["~/Projects", "/srv"],
      worktree_dir: "~/wt",
      create_pr_prompt: "/create-pr",
    });
  });
});

describe("LiveServerSettings", () => {
  it("loads the server's settings into the form", async () => {
    getSettings.mockResolvedValue({ ...stored, worktree_dir: "~/worktrees", summaries: true });
    await render();
    expect(rootInputs().map((i) => i.value)).toEqual(["~/Projects"]);
    const worktree = document.querySelector<HTMLInputElement>(
      'input[placeholder="Next to each repository"]',
    )!;
    expect(worktree.value).toBe("~/worktrees");
    expect(
      document.querySelector<HTMLInputElement>('[role="switch"], input[type="checkbox"]')!.checked,
    ).toBe(true);
  });

  it("saves only the fields changed here over what the server holds now", async () => {
    getSettings.mockResolvedValueOnce({ ...stored, create_pr_prompt: "/old" });
    // Meanwhile the summaries went on, the default terminal changed and so
    // did the prompt, elsewhere.
    getSettings.mockResolvedValueOnce({
      ...stored,
      summaries: true,
      default_terminal: "tmux",
      create_pr_prompt: "/theirs",
    });
    putSettings.mockImplementation(async (body) => body);
    await render();
    type(
      document.querySelector<HTMLInputElement>('input[placeholder="Next to each repository"]')!,
      "~/wt",
    );
    type(document.querySelector<HTMLInputElement>('input[placeholder="/create-pr"]')!, "/mine");
    button("Save").click();
    await settle();
    expect(putSettings).toHaveBeenCalledExactlyOnceWith({
      repo_roots: ["~/Projects"],
      worktree_dir: "~/wt",
      default_terminal: "tmux",
      summaries: true,
      create_pr_prompt: "/mine",
      ask_before_agent_resume: true,
    });
  });

  it("saves every field at once, trimmed", async () => {
    getSettings.mockResolvedValue(stored);
    putSettings.mockImplementation(async (body) => body);
    await render();
    button("Add folder").click();
    flushSync();
    type(rootInput(1), " /srv/repos ");
    type(
      document.querySelector<HTMLInputElement>('input[placeholder="/create-pr"]')!,
      "/create-pr",
    );
    button("Save").click();
    await settle();
    expect(putSettings).toHaveBeenCalledWith({
      ...stored,
      repo_roots: ["~/Projects", "/srv/repos"],
      create_pr_prompt: "/create-pr",
    });
    expect(document.querySelector('.live-server [role="status"]')!.textContent).toBe("Saved");
  });

  it("marks a folder the server would refuse and does not save", async () => {
    getSettings.mockResolvedValue(stored);
    await render();
    type(rootInput(0), "Projects");
    button("Save").click();
    await settle();
    expect(putSettings).not.toHaveBeenCalled();
    const error = document.querySelector('.live-server [role="alert"]')!;
    expect(error.textContent!.trim()).toBe("Use an absolute path, or one that starts with ~/");
    expect(rootInput(0).getAttribute("aria-describedby")).toBe(error.id);
  });

  it("shows the server's reason when it refuses the settings", async () => {
    getSettings.mockResolvedValue(stored);
    putSettings.mockRejectedValue(new ApiError(400, "default_terminal: unknown terminal"));
    await render();
    button("Save").click();
    await settle();
    expect(document.querySelector('.live-server [role="alert"]')!.textContent).toBe(
      "Couldn't save the settings: default_terminal: unknown terminal",
    );
  });

  it("says when this server cannot keep the settings", async () => {
    getSettings.mockRejectedValue(new ApiError(503, "unavailable"));
    await render();
    expect(document.querySelector(".live-server")!.textContent).toContain(
      "This server can't keep these settings",
    );
    expect(rootInputs()).toHaveLength(0);
  });
});

describe("LiveServerSettings: asking before an agent resumes", () => {
  function askSwitch(): HTMLInputElement {
    return document.querySelector<HTMLInputElement>(
      'input[aria-label="Ask before an agent resumes a session"]',
    )!;
  }

  it("saves the switch turned off", async () => {
    getSettings.mockResolvedValue(stored);
    putSettings.mockImplementation(async (body) => body);
    await render();
    expect(askSwitch().checked).toBe(true);
    askSwitch().click();
    flushSync();
    button("Save").click();
    await settle();
    expect(putSettings).toHaveBeenCalledExactlyOnceWith({
      ...stored,
      ask_before_agent_resume: false,
    });
  });

  it("keeps the server's value when the form left the switch alone", async () => {
    getSettings.mockResolvedValueOnce(stored);
    // "Don't ask again" in an agent's request turned it off meanwhile.
    getSettings.mockResolvedValueOnce({ ...stored, ask_before_agent_resume: false });
    putSettings.mockImplementation(async (body) => body);
    await render();
    type(document.querySelector<HTMLInputElement>('input[placeholder="/create-pr"]')!, "/pr");
    button("Save").click();
    await settle();
    expect(putSettings).toHaveBeenCalledExactlyOnceWith({
      ...stored,
      create_pr_prompt: "/pr",
      ask_before_agent_resume: false,
    });
  });
});

describe("LiveServerSettings: import from the earlier app", () => {
  const earlier: LiveImportResponse = {
    available: true,
    imported: { settings: ["repo_roots", "ask_before_agent_resume"], titles: 3 },
    skipped: [
      { key: "terminalApp", reason: "unsupported_terminal" },
      { key: "session-meta.json", reason: "already_set", count: 2 },
      { key: "editor", reason: "some_new_reason" as never },
    ],
    browser_prefs: {
      notifications: false,
      notification_sound: true,
      show_keyboard_hints: false,
      stale_threshold_minutes: 30,
    },
  };

  beforeEach(() => {
    localStorage.clear();
    livePrefs.stored = {};
  });

  function card(): HTMLElement | null {
    return document.querySelector<HTMLElement>('[data-testid="live-import"]');
  }

  function items(testid: string): string[] {
    return [...document.querySelectorAll(`[data-testid="${testid}"] li`)].map((li) =>
      li.textContent!.replace(/\s+/g, " ").trim(),
    );
  }

  it("offers nothing when the earlier app left no files", async () => {
    getSettings.mockResolvedValue(stored);
    await render();
    expect(previewImport).toHaveBeenCalledTimes(1);
    expect(card()).toBeNull();
  });

  it("previews the import, imports, keeps the browser preferences and refreshes the form", async () => {
    getSettings.mockResolvedValueOnce(stored);
    getSettings.mockResolvedValueOnce({
      ...stored,
      repo_roots: ["~/Projects", "~/Code"],
      ask_before_agent_resume: false,
    });
    previewImport.mockResolvedValue(earlier);
    runImport.mockResolvedValue(earlier);
    await render();

    expect(items("live-import-changes")).toEqual([
      "Repository folders",
      "Ask before an agent resumes a session",
      "Notify when a session needs you or finishes a turn",
      "Show keyboard shortcuts",
      "Titles and descriptions of 3 sessions",
    ]);
    expect(items("live-import-skipped")).toEqual([
      "terminalApp: new sessions can't open in that terminal app",
      "session-meta.json: this app has its own value, which stays (2 sessions)",
      "editor: some_new_reason",
      "staleThresholdMinutes: this app has no such setting",
    ]);
    // The dry run changes nothing here.
    expect(runImport).not.toHaveBeenCalled();
    expect(localStorage.getItem(LIVE_PREFS_KEY)).toBeNull();

    button("Import").click();
    await settle();
    expect(runImport).toHaveBeenCalledTimes(1);
    // Only what differs is kept; the rest follows this app's defaults.
    expect(JSON.parse(localStorage.getItem(LIVE_PREFS_KEY)!)).toEqual({
      notifications: false,
      showHints: false,
    });
    expect(getSettings).toHaveBeenCalledTimes(2);
    expect(rootInputs().map((i) => i.value)).toEqual(["~/Projects", "~/Code"]);
    expect(
      document.querySelector<HTMLInputElement>(
        'input[aria-label="Ask before an agent resumes a session"]',
      )!.checked,
    ).toBe(false);
    expect(card()!.textContent).toContain("Imported");
    expect(card()!.querySelector('[role="status"]')!.textContent).toBe(
      "Import finished. The form below shows the imported settings.",
    );
    expect([...card()!.querySelectorAll("button")]).toHaveLength(0);
  });

  it("shows no card once an import would change nothing here", async () => {
    getSettings.mockResolvedValue(stored);
    previewImport.mockResolvedValue({
      available: true,
      imported: { settings: [], titles: 0 },
      skipped: [{ key: "terminalApp", reason: "already_set" }],
      browser_prefs: { notifications: true, show_keyboard_hints: true },
    });
    await render();
    expect(previewImport).toHaveBeenCalledTimes(1);
    expect(card()).toBeNull();
  });

  it("leaves the preferences this browser has set as they are", async () => {
    livePrefs.set("notifications", true);
    livePrefs.set("showHints", false);
    getSettings.mockResolvedValue(stored);
    previewImport.mockResolvedValue({
      available: true,
      imported: { settings: [], titles: 0 },
      skipped: [],
      browser_prefs: { notifications: false, show_keyboard_hints: true, always_notify: true },
    });
    runImport.mockResolvedValue({
      available: true,
      imported: { settings: [], titles: 0 },
      skipped: [],
      browser_prefs: { notifications: false, show_keyboard_hints: true, always_notify: true },
    });
    await render();
    expect(items("live-import-changes")).toEqual(["Notify also while this window is in front"]);

    button("Import").click();
    await settle();
    expect(JSON.parse(localStorage.getItem(LIVE_PREFS_KEY)!)).toEqual({
      notifications: true,
      showHints: false,
      alwaysNotify: true,
    });
  });

  it("offers nothing when the only differences are preferences set here", async () => {
    livePrefs.set("notifications", true);
    getSettings.mockResolvedValue(stored);
    previewImport.mockResolvedValue({
      available: true,
      imported: { settings: [], titles: 0 },
      skipped: [],
      browser_prefs: { notifications: false },
    });
    await render();
    expect(card()).toBeNull();
  });

  it("says why the import failed and keeps the preferences", async () => {
    getSettings.mockResolvedValue(stored);
    previewImport.mockResolvedValue(earlier);
    runImport.mockRejectedValue(new ApiError(409, "the [live] table cannot be read"));
    await render();
    button("Import").click();
    await settle();
    expect(card()!.querySelector('[role="alert"]')!.textContent).toBe(
      "Couldn't import the settings: the [live] table cannot be read",
    );
    expect(localStorage.getItem(LIVE_PREFS_KEY)).toBeNull();
    expect(getSettings).toHaveBeenCalledTimes(1);
  });
});
