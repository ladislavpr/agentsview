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
  default_folder: "~/Projects",
  ask_for_folder: true,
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

function folderInput(): HTMLInputElement | null {
  return document.querySelector<HTMLInputElement>('input[placeholder="~/Projects/my-app"]');
}

function askFolderSwitch(): HTMLInputElement {
  return document.querySelector<HTMLInputElement>(
    'input[aria-label="Ask for a folder each time"]',
  )!;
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

  it("trims the settings", () => {
    expect(
      normalizeSettings({
        ...stored,
        default_folder: " /srv/app ",
        ask_for_folder: false,
        worktree_dir: " ~/wt ",
        create_pr_prompt: " /create-pr ",
      }),
    ).toEqual({
      ...stored,
      default_folder: "/srv/app",
      ask_for_folder: false,
      worktree_dir: "~/wt",
      create_pr_prompt: "/create-pr",
    });
  });

  it("asks for the folder when there is no default one", () => {
    expect(
      normalizeSettings({ ...stored, default_folder: "  ", ask_for_folder: false }),
    ).toMatchObject({ default_folder: "", ask_for_folder: true });
  });
});

describe("LiveServerSettings", () => {
  it("loads the server's settings into the form", async () => {
    getSettings.mockResolvedValue({ ...stored, worktree_dir: "~/worktrees", summaries: true });
    await render();
    expect(folderInput()!.value).toBe("~/Projects");
    const worktree = document.querySelector<HTMLInputElement>(
      'input[placeholder="Next to each repository"]',
    )!;
    expect(worktree.value).toBe("~/worktrees");
    expect(
      document.querySelector<HTMLInputElement>('input[aria-label="Summarize running sessions"]')!
        .checked,
    ).toBe(true);
  });

  it("turns off asking for the folder only while there is a default one", async () => {
    getSettings.mockResolvedValue({ ...stored, default_folder: "" });
    putSettings.mockImplementation(async (body) => body);
    await render();
    expect(askFolderSwitch().checked).toBe(true);
    expect(askFolderSwitch().disabled).toBe(true);

    type(folderInput()!, "~/Projects/shop");
    expect(askFolderSwitch().disabled).toBe(false);
    askFolderSwitch().click();
    flushSync();
    button("Save").click();
    await settle();
    expect(putSettings).toHaveBeenCalledExactlyOnceWith({
      ...stored,
      default_folder: "~/Projects/shop",
      ask_for_folder: false,
    });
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
      default_folder: "~/Projects",
      ask_for_folder: true,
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
    type(folderInput()!, " /srv/repos ");
    type(
      document.querySelector<HTMLInputElement>('input[placeholder="/create-pr"]')!,
      "/create-pr",
    );
    button("Save").click();
    await settle();
    expect(putSettings).toHaveBeenCalledWith({
      ...stored,
      default_folder: "/srv/repos",
      create_pr_prompt: "/create-pr",
    });
    expect(document.querySelector('.live-server [role="status"]')!.textContent).toBe("Saved");
  });

  it("marks a folder the server would refuse and does not save", async () => {
    getSettings.mockResolvedValue(stored);
    await render();
    type(folderInput()!, "Projects");
    button("Save").click();
    await settle();
    expect(putSettings).not.toHaveBeenCalled();
    const error = document.querySelector('.live-server [role="alert"]')!;
    expect(error.textContent!.trim()).toBe("Use an absolute path, or one that starts with ~/");
    expect(folderInput()!.getAttribute("aria-describedby")).toBe(error.id);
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
    expect(folderInput()).toBeNull();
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
    imported: { settings: ["default_terminal", "ask_before_agent_resume"], titles: 3 },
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
      default_terminal: "iterm",
      ask_before_agent_resume: false,
    });
    previewImport.mockResolvedValue(earlier);
    runImport.mockResolvedValue(earlier);
    await render();

    expect(items("live-import-changes")).toEqual([
      "New sessions open in",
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
    expect(
      document
        .querySelector('[aria-label="New sessions open in"] [aria-checked="true"]')!
        .textContent!.trim(),
    ).toBe("iTerm2");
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
