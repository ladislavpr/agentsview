// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { flushSync, mount, tick, unmount } from "svelte";
import type { LivelivecfgSettings } from "../../api/generated/index";
import { ApiError } from "../../api/runtime.js";

const { getSettings, putSettings } = vi.hoisted(() => ({
  getSettings: vi.fn(),
  putSettings: vi.fn<(body: LivelivecfgSettings) => Promise<LivelivecfgSettings>>(),
}));

vi.mock("../../api/generated/index", () => ({
  LiveService: { getApiV1LiveSettings: getSettings, putApiV1LiveSettings: putSettings },
}));

const { default: LiveServerSettings } = await import("./LiveServerSettings.svelte");
const { liveServerSettings, normalizeSettings, validFolder } =
  await import("../../stores/liveServerSettings.svelte.js");

const stored: LivelivecfgSettings = {
  repo_roots: ["~/Projects"],
  worktree_dir: "",
  default_terminal: "builtin",
  summaries: false,
  create_pr_prompt: "",
  ask_before_agent_resume: true,
};

let component: ReturnType<typeof mount> | undefined;

beforeEach(() => {
  getSettings.mockReset();
  putSettings.mockReset();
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
