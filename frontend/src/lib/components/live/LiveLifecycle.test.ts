// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { flushSync, mount, tick, unmount } from "svelte";
import type { LiveSession } from "../../api/generated/index";
import { ApiError } from "../../api/runtime.js";
import { liveSession, work } from "../../test-support/liveWork.js";

const api = vi.hoisted(() => ({
  close: vi.fn(),
  kill: vi.fn(),
  cleanup: vi.fn(),
  reattach: vi.fn(),
  create: vi.fn(),
  folders: vi.fn(),
  settings: vi.fn(),
  putSettings: vi.fn(),
}));
interface FlashOptions {
  tone: string;
  durationMs?: number;
  action?: { label: string; onclick: () => void };
}
const { flash } = vi.hoisted(() => ({
  flash: vi.fn<(message: string, options: FlashOptions) => void>(),
}));

vi.mock("../../api/generated/index", () => ({
  LiveService: {
    postApiV1LiveSessionsByIdClose: api.close,
    postApiV1LiveSessionsByIdKill: api.kill,
    postApiV1LiveSessionsByIdCleanup: api.cleanup,
    postApiV1LiveSessionsByIdReattach: api.reattach,
    postApiV1LiveSessions: api.create,
    getApiV1LiveFolders: api.folders,
    getApiV1LiveSettings: api.settings,
    putApiV1LiveSettings: api.putSettings,
  },
}));

vi.mock("@kenn-io/kit-ui", async (original) => ({
  ...(await original<typeof import("@kenn-io/kit-ui")>()),
  showFlash: flash,
}));

const { default: LiveSessionMenu } = await import("./LiveSessionMenu.svelte");
const { default: LiveNewSessionDialog } = await import("./LiveNewSessionDialog.svelte");
const { liveLifecycle, cleanupNotice, closeNotice } =
  await import("../../stores/liveLifecycle.svelte.js");
const { router } = await import("../../stores/router.svelte.js");
const settingsWith = (patch: Record<string, unknown> = {}) => ({
  default_folder: "",
  ask_for_folder: true,
  worktree_dir: "",
  default_terminal: "builtin",
  summaries: false,
  create_pr_prompt: "",
  ask_before_agent_resume: true,
  ...patch,
});
const { liveServerSettings } = await import("../../stores/liveServerSettings.svelte.js");

let component: ReturnType<typeof mount> | undefined;

beforeEach(() => {
  for (const fn of Object.values(api)) fn.mockReset();
  flash.mockReset();
  api.settings.mockResolvedValue(settingsWith());
});

afterEach(() => {
  if (component) unmount(component);
  component = undefined;
  liveLifecycle.stopAwaiting();
  document.body.innerHTML = "";
  window.history.replaceState(null, "", "/");
});

async function settle() {
  for (let i = 0; i < 4; i++) {
    await Promise.resolve();
    await tick();
  }
  flushSync();
}

describe("teardown notices", () => {
  it("says whether the terminal closed", () => {
    expect(closeNotice({ terminal: "closed" })).toBe("Session ended and its terminal closed.");
    expect(closeNotice({ terminal: "left_open" })).toBe(
      "Session ended. Its terminal stays open: close it yourself.",
    );
  });

  it("says what happened to the branch and the tab after a cleanup", () => {
    expect(cleanupNotice({ terminal: "closed", branch: "feat/cart", branch_deleted: true })).toBe(
      "Worktree removed and branch feat/cart deleted.",
    );
    expect(
      cleanupNotice({ terminal: "left_open", branch: "feat/cart", branch_deleted: false }),
    ).toBe("Worktree removed. Branch feat/cart is kept. The session's terminal stays open.");
    expect(cleanupNotice({ terminal: "none", branch_deleted: false })).toBe("Worktree removed.");
  });
});

describe("LiveSessionMenu", () => {
  function render(session: LiveSession) {
    component = mount(LiveSessionMenu, { target: document.body, props: { session } });
    flushSync();
  }

  function choose(text: string) {
    document.querySelector<HTMLButtonElement>(".live-menu button")!.click();
    flushSync();
    const item = [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find(
      (el) => el.textContent!.trim() === text,
    );
    if (!item) throw new Error(`no menu item ${text}`);
    item.click();
    flushSync();
  }

  // Each X names the session it closes.
  function closeWithX() {
    document
      .querySelector<HTMLButtonElement>(
        '.live-menu button[aria-label="Close session: Add the cart page"]',
      )!
      .click();
    flushSync();
  }

  function confirmDialog(): HTMLElement {
    return document.querySelector<HTMLElement>('[role="dialog"]')!;
  }

  function confirmButton(): HTMLButtonElement {
    const footer = [...confirmDialog().querySelectorAll<HTMLButtonElement>("button")];
    return footer.at(-1)!;
  }

  it("asks before closing, warns about a working session, and shows what happened", async () => {
    api.close.mockResolvedValue({ terminal: "left_open" });
    const s = liveSession({ status: "working" });
    render(s);
    closeWithX();
    const dialog = confirmDialog();
    expect(dialog.textContent).toContain("Close this session?");
    expect(dialog.textContent).toContain("It is still working: closing stops it mid-task.");
    expect(api.close).not.toHaveBeenCalled();

    confirmButton().click();
    await settle();
    expect(api.close).toHaveBeenCalledWith({ id: s.id });
    expect(flash).toHaveBeenCalledWith(
      "Session ended. Its terminal stays open: close it yourself.",
      { tone: "success" },
    );
    expect(document.querySelector('[role="dialog"]')).toBeNull();
  });

  it("cancelling the confirmation ends nothing", () => {
    render(liveSession());
    choose("End, keep its tab…");
    const cancel = [...confirmDialog().querySelectorAll<HTMLButtonElement>("button")].find(
      (b) => b.textContent!.trim() === "Cancel",
    )!;
    cancel.click();
    flushSync();
    expect(document.querySelector('[role="dialog"]')).toBeNull();
    expect(api.kill).not.toHaveBeenCalled();
  });

  it("offers to end the session when closing it failed", async () => {
    api.close.mockRejectedValue(new ApiError(500, "the tab would not close"));
    api.kill.mockResolvedValue(undefined);
    const s = liveSession();
    render(s);
    closeWithX();
    confirmButton().click();
    await settle();
    expect(flash).toHaveBeenCalledTimes(1);
    const [message, options] = flash.mock.calls[0]!;
    expect(message).toBe("Couldn't close the session: the tab would not close");
    expect(options.tone).toBe("danger");
    expect(options.action?.label).toBe("End it instead");

    options.action!.onclick();
    flushSync();
    expect(confirmDialog().textContent).toContain("End this session?");
    confirmButton().click();
    await settle();
    expect(api.kill).toHaveBeenCalledWith({ id: s.id });
  });

  it("explains that cleaning up removes the worktree and may delete its branch", async () => {
    api.cleanup.mockResolvedValue({
      terminal: "closed",
      branch: "feat/cart",
      branch_deleted: true,
    });
    const s = liveSession({
      work: work({ root: "/work/shop-feat-cart", main_worktree: "/work/shop" }),
    });
    render(s);
    choose("Clean up worktree…");
    const text = confirmDialog().textContent!;
    // Nothing to lose: the plain confirmation.
    expect(confirmDialog().querySelector('[role="alert"]')).toBeNull();
    expect(confirmButton().textContent!.trim()).toBe("Clean up");
    expect(text).toContain("the worktree /work/shop-feat-cart is removed");
    expect(text).toContain("Its branch feat/cart is deleted too when the app made the worktree");
    confirmButton().click();
    await settle();
    expect(api.cleanup).toHaveBeenCalledWith(
      { id: s.id },
      { expected_path: "/work/shop-feat-cart", force: false },
    );
    expect(flash).toHaveBeenCalledWith("Worktree removed and branch feat/cart deleted.", {
      tone: "success",
    });
  });

  it("keeps each card's menu disabled until its own request is answered", async () => {
    const answers: Array<(value: unknown) => void> = [];
    api.close.mockImplementation(() => new Promise((resolve) => answers.push(resolve)));
    api.kill.mockImplementation(() => new Promise((resolve) => answers.push(resolve)));
    const a = liveSession({ id: "0b6c3a52-1111-4222-8333-94445555aaaa" });
    const b = liveSession({ id: "0b6c3a52-1111-4222-8333-94445555bbbb" });
    const targetA = document.body.appendChild(document.createElement("div"));
    const targetB = document.body.appendChild(document.createElement("div"));
    const menuA = mount(LiveSessionMenu, { target: targetA, props: { session: a } });
    const menuB = mount(LiveSessionMenu, { target: targetB, props: { session: b } });
    flushSync();
    const trigger = (target: HTMLElement) => target.querySelector<HTMLButtonElement>("button")!;
    const closeButton = (target: HTMLElement) =>
      target.querySelector<HTMLButtonElement>('button[aria-label^="Close session"]')!;
    async function teardownFrom(target: HTMLElement, item: string | null) {
      if (item === null) {
        closeButton(target).click();
      } else {
        trigger(target).click();
        flushSync();
        [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')]
          .find((el) => el.textContent!.trim() === item)!
          .click();
      }
      flushSync();
      confirmButton().click();
      await settle();
    }
    try {
      await teardownFrom(targetA, null);
      await teardownFrom(targetB, "End, keep its tab…");
      expect(trigger(targetA).disabled).toBe(true);
      expect(closeButton(targetA).disabled).toBe(true);
      expect(trigger(targetB).disabled).toBe(true);

      answers[0]!({ terminal: "closed" });
      await settle();
      expect(trigger(targetA).disabled).toBe(false);
      expect(closeButton(targetA).disabled).toBe(false);
      expect(trigger(targetB).disabled).toBe(true);

      answers[1]!(undefined);
      await settle();
      expect(trigger(targetB).disabled).toBe(false);
    } finally {
      unmount(menuA);
      unmount(menuB);
    }
  });

  it("names the work a clean-up loses and runs it only after the loss is accepted", async () => {
    api.cleanup.mockResolvedValue({
      terminal: "closed",
      branch: "feat/cart",
      branch_deleted: true,
    });
    const s = liveSession({
      work: work({
        root: "/work/shop-feat-cart",
        main_worktree: "/work/shop",
        changes: [
          {
            path: "/work/shop-feat-cart",
            name: "shop",
            own_files: ["a.ts"],
            other_files: 1,
            other_paths: [],
          },
        ],
        unpushed: [{ path: "/work/shop-feat-cart", name: "shop", branch: "feat/cart" }],
      }),
    });
    render(s);
    choose("Clean up worktree…");
    const alert = confirmDialog().querySelector('[role="alert"]')!;
    expect(alert.textContent).toContain("It has 2 uncommitted files: they are lost.");
    expect(alert.textContent).toContain(
      "Branch feat/cart has commits no open pull request contains: they are lost if the branch is deleted.",
    );
    expect(confirmButton().textContent!.trim()).toBe("Clean up and lose this work");
    expect(confirmButton().disabled).toBe(true);
    confirmButton().click();
    await settle();
    expect(api.cleanup).not.toHaveBeenCalled();

    confirmDialog().querySelector<HTMLInputElement>('input[type="checkbox"]')!.click();
    flushSync();
    expect(confirmButton().disabled).toBe(false);
    confirmButton().click();
    await settle();
    expect(api.cleanup).toHaveBeenCalledWith(
      { id: s.id },
      { expected_path: "/work/shop-feat-cart", force: true },
    );
  });

  /** A linked worktree whose snapshot shows nothing to lose. */
  function cleanWorktree() {
    return liveSession({
      work: work({
        root: "/work/shop-feat-cart",
        main_worktree: "/work/shop",
        branch: "feat/cart",
      }),
    });
  }

  function tickLoss() {
    confirmDialog().querySelector<HTMLInputElement>('input[type="checkbox"]')!.click();
    flushSync();
  }

  it("asks again with the server's counts when it finds work to lose, then forces", async () => {
    api.cleanup
      .mockRejectedValueOnce(
        new ApiError(409, "cleaning up would lose work", "would_lose_work", {
          code: "would_lose_work",
          error: "cleaning up would lose work",
          uncommitted: 3,
          unpushed_commits: 1,
        }),
      )
      .mockResolvedValueOnce({ terminal: "closed", branch: "feat/cart", branch_deleted: true });
    const s = cleanWorktree();
    render(s);
    choose("Clean up worktree…");
    expect(confirmButton().textContent!.trim()).toBe("Clean up");
    confirmButton().click();
    await settle();
    expect(api.cleanup).toHaveBeenLastCalledWith(
      { id: s.id },
      { expected_path: "/work/shop-feat-cart", force: false },
    );
    // No error notice: the dialog opens again with what the server found.
    expect(flash).not.toHaveBeenCalled();
    const alert = confirmDialog().querySelector('[role="alert"]')!;
    expect(alert.textContent).toContain("It has 3 uncommitted files: they are lost.");
    expect(alert.textContent).toContain(
      "It has 1 commit that is on no remote and no other branch: it is lost.",
    );
    expect(confirmButton().textContent!.trim()).toBe("Clean up and lose this work");
    expect(confirmButton().disabled).toBe(true);

    tickLoss();
    confirmButton().click();
    await settle();
    expect(api.cleanup).toHaveBeenCalledTimes(2);
    expect(api.cleanup).toHaveBeenLastCalledWith(
      { id: s.id },
      { expected_path: "/work/shop-feat-cart", force: true },
    );
    expect(flash).toHaveBeenCalledWith("Worktree removed and branch feat/cart deleted.", {
      tone: "success",
    });
  });

  it("names the folder the server would remove when the worktree changed, without forcing", async () => {
    api.cleanup
      .mockRejectedValueOnce(
        new ApiError(409, "the session's worktree is not the one confirmed", "path_changed", {
          code: "path_changed",
          error: "the session's worktree is not the one confirmed",
          path: "/work/shop-feat-cart-2",
        }),
      )
      .mockResolvedValueOnce({ terminal: "closed", branch_deleted: false });
    // The snapshot shows work to lose in the old folder, and the user
    // accepts losing it.
    const s = liveSession({
      work: work({
        root: "/work/shop-feat-cart",
        main_worktree: "/work/shop",
        branch: "feat/cart",
        changes: [
          {
            path: "/work/shop-feat-cart",
            name: "shop",
            own_files: [],
            other_files: 1,
            other_paths: [],
          },
        ],
      }),
    });
    render(s);
    choose("Clean up worktree…");
    tickLoss();
    confirmButton().click();
    await settle();
    expect(api.cleanup).toHaveBeenLastCalledWith(
      { id: s.id },
      { expected_path: "/work/shop-feat-cart", force: true },
    );

    const text = confirmDialog().textContent!;
    expect(text).toContain(
      "The session's worktree changed after this dialog opened. Confirm the folder that is removed now.",
    );
    expect(text).toContain("the worktree /work/shop-feat-cart-2 is removed");
    expect(text).not.toContain("/work/shop-feat-cart is removed");
    // The branch and the loss the dialog named were the old folder's.
    expect(text).not.toContain("Its branch feat/cart");
    expect(confirmDialog().querySelector('[role="alert"]')).toBeNull();
    expect(flash).not.toHaveBeenCalled();

    confirmButton().click();
    await settle();
    expect(api.cleanup).toHaveBeenLastCalledWith(
      { id: s.id },
      { expected_path: "/work/shop-feat-cart-2", force: false },
    );
    expect(flash).toHaveBeenCalledWith("Worktree removed.", { tone: "success" });
  });

  it.each([
    [
      new ApiError(409, "the app did not make this worktree", "not_app_worktree"),
      "This worktree was not made by the app, so it is left alone. Remove it yourself if you no longer need it.",
    ],
    [
      new ApiError(409, "a session started here", "recently_started"),
      "A session started in this worktree less than a minute ago, so it is left alone for now. Try again in a minute.",
    ],
    [
      new ApiError(409, "another session uses it", "worktree_in_use"),
      "Another running session uses this worktree, so it is left alone.",
    ],
    [
      new ApiError(409, "git cannot remove it", "worktree_has_submodules"),
      "Git can't remove a worktree that holds submodules. Remove it yourself.",
    ],
    [
      new ApiError(403, "only available to this machine's own app"),
      "This is only available on this computer: open agentsview at localhost on the machine it runs on.",
    ],
  ])("explains a refused clean-up (%s)", async (err, message) => {
    api.cleanup.mockRejectedValue(err);
    render(cleanWorktree());
    choose("Clean up worktree…");
    confirmButton().click();
    await settle();
    expect(flash).toHaveBeenCalledWith(message, { tone: "danger", durationMs: 8000 });
    expect(document.querySelector('[role="dialog"]')).toBeNull();
  });

  it("asks for the loss again each time the clean-up dialog opens", () => {
    const s = liveSession({
      work: work({
        root: "/work/shop-feat-cart",
        main_worktree: "/work/shop",
        changes: [
          {
            path: "/work/shop-feat-cart",
            name: "shop",
            own_files: [],
            other_files: 1,
            other_paths: [],
          },
        ],
      }),
    });
    render(s);
    choose("Clean up worktree…");
    confirmDialog().querySelector<HTMLInputElement>('input[type="checkbox"]')!.click();
    flushSync();
    [...confirmDialog().querySelectorAll<HTMLButtonElement>("button")]
      .find((b) => b.textContent!.trim() === "Cancel")!
      .click();
    flushSync();
    choose("Clean up worktree…");
    expect(confirmButton().disabled).toBe(true);
  });

  it("offers cleanup only in a linked worktree and reattach only for detached tmux", () => {
    render(liveSession());
    document.querySelector<HTMLButtonElement>(".live-menu button")!.click();
    flushSync();
    const items = [...document.querySelectorAll('[role="menuitem"]')].map((el) =>
      el.textContent!.trim(),
    );
    expect(items).not.toContain("Clean up worktree…");
    expect(items).not.toContain("Reattach tmux");
  });

  it("reattaches a detached tmux session", async () => {
    api.reattach.mockResolvedValue({});
    const s = liveSession({
      orphaned: true,
      terminal: { app: "tmux", app_name: "tmux", tmux: { session: "shop", window: 1, pane: 3 } },
    });
    render(s);
    choose("Reattach tmux");
    await settle();
    expect(api.reattach).toHaveBeenCalledWith({ id: s.id }, {});
    expect(flash).toHaveBeenCalledWith("Reattached: the tmux session opens in a new tab.", {
      tone: "success",
    });
  });
});

describe("LiveNewSessionDialog", () => {
  const onclose = vi.fn();

  beforeEach(() => {
    onclose.mockReset();
    // Each dialog reads the settings afresh.
    liveServerSettings.current = null;
    api.folders.mockResolvedValue({ folders: ["/work/shop", "/work/api"] });
  });

  async function render(advanced = false) {
    component = mount(LiveNewSessionDialog, {
      target: document.body,
      props: { onclose, advanced },
    });
    await settle();
  }

  function startButton(): HTMLButtonElement {
    return [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find((b) =>
      b.textContent!.includes("Start session"),
    )!;
  }

  function trigger(): HTMLButtonElement {
    return document.querySelector<HTMLButtonElement>(".kit-typeahead__trigger")!;
  }

  async function chooseOption(text: string) {
    const option = [...document.querySelectorAll<HTMLElement>('[role="option"]')].find((el) =>
      el.textContent!.includes(text),
    )!;
    option.dispatchEvent(new MouseEvent("mousedown", { bubbles: true }));
    await settle();
  }

  async function pickFolder(label: string) {
    trigger().click();
    await settle();
    await chooseOption(label);
  }

  async function typeFolder(path: string) {
    trigger().click();
    await settle();
    const search = document.querySelector<HTMLInputElement>('input[role="combobox"]')!;
    search.value = path;
    search.dispatchEvent(new Event("input", { bubbles: true }));
    await settle();
    await chooseOption(`Use ${path}`);
  }

  /** The branch and base branch fields, in Advanced. */
  function textInputs(): HTMLInputElement[] {
    return [...document.querySelectorAll<HTMLInputElement>('[role="dialog"] input')].filter(
      (el) => el.type === "text" && el.getAttribute("role") !== "combobox",
    );
  }

  function setText(el: HTMLInputElement, value: string) {
    el.value = value;
    el.dispatchEvent(new Event("input", { bubbles: true }));
    flushSync();
  }

  it("starts in the most recent folder unless the settings name a default", async () => {
    api.create.mockResolvedValue({
      path: "/work/shop",
      worktree_created: false,
      tmux_window: false,
    });
    await render();
    expect(trigger().textContent).toContain("/work/shop");
    startButton().click();
    await settle();
    expect(api.create).toHaveBeenCalledWith({
      folder: "/work/shop",
      terminal: "builtin",
      tmux: false,
    });
    expect(onclose).toHaveBeenCalled();
    expect(flash).toHaveBeenCalledWith("The session starts in /work/shop.", { tone: "success" });
    expect(api.putSettings).not.toHaveBeenCalled();
  });

  it("starts on the default folder from the settings", async () => {
    api.settings.mockResolvedValue(settingsWith({ default_folder: "~/code/app" }));
    api.create.mockResolvedValue({
      path: "/home/me/code/app",
      worktree_created: false,
      tmux_window: false,
    });
    await render();
    startButton().click();
    await settle();
    expect(api.create).toHaveBeenCalledWith({
      folder: "~/code/app",
      terminal: "builtin",
      tmux: false,
    });
  });

  it("starts in a typed folder and makes it the default when asked", async () => {
    api.create.mockResolvedValue({
      path: "/srv/other",
      worktree_created: false,
      tmux_window: false,
    });
    api.putSettings.mockImplementation(async (body: unknown) => body);
    await render();
    await typeFolder("/srv/other");
    document.querySelector<HTMLInputElement>('[role="dialog"] input[type="checkbox"]')!.click();
    flushSync();
    startButton().click();
    await settle();
    expect(api.create).toHaveBeenCalledWith({
      folder: "/srv/other",
      terminal: "builtin",
      tmux: false,
    });
    expect(api.putSettings).toHaveBeenCalledExactlyOnceWith(
      settingsWith({ default_folder: "/srv/other", ask_for_folder: false }),
    );
  });

  it("refuses a relative folder before asking the server", async () => {
    await render();
    await typeFolder("code/app");
    expect(document.querySelector('[role="dialog"] [role="alert"]')!.textContent).toBe(
      "Use an absolute path, or one that starts with ~/",
    );
    expect(startButton().disabled).toBe(true);
  });

  it("starts a session on a branch in the built-in terminal and opens it once it shows up", async () => {
    api.create.mockResolvedValue({
      path: "/work/api-feat-cart",
      worktree_created: true,
      tmux_window: false,
      terminal_id: "term-1",
    });
    router.navigate("live");
    await render(true);
    await pickFolder("api");
    const [branch, base] = textInputs();
    setText(branch!, "feat/cart");
    setText(base!, "main");

    startButton().click();
    await settle();
    expect(api.create).toHaveBeenCalledWith({
      folder: "/work/api",
      branch: "feat/cart",
      base_branch: "main",
      terminal: "builtin",
      tmux: false,
    });
    expect(onclose).toHaveBeenCalled();
    expect(flash).toHaveBeenCalledWith(
      "Starting the session in the built-in terminal. Its page opens once it runs.",
      { tone: "success" },
    );
    expect(liveLifecycle.awaiting).toBe("term-1");

    // A snapshot without it changes nothing; the one with it opens its page.
    const other = liveSession({
      id: "other",
      terminal: { app: "builtin", app_name: "", id: "term-0" },
    });
    liveLifecycle.found([other]);
    expect(router.route).not.toBe("sessions");
    const started = liveSession({ terminal: { app: "builtin", app_name: "", id: "term-1" } });
    liveLifecycle.found([other, started]);
    expect(liveLifecycle.awaiting).toBeNull();
    expect(router.route).toBe("sessions");
    expect(router.sessionId).toBe(started.id);
  });

  it("opens Advanced only when asked to", async () => {
    await render();
    expect(document.querySelector<HTMLDetailsElement>('[role="dialog"] details')!.open).toBe(false);
    unmount(component!);
    component = undefined;
    document.body.innerHTML = "";
    await render(true);
    expect(document.querySelector<HTMLDetailsElement>('[role="dialog"] details')!.open).toBe(true);
  });

  it("keeps the terminal the user picked when the server's default arrives later", async () => {
    let answer: (value: unknown) => void = () => {};
    api.settings.mockImplementation(() => new Promise((resolve) => (answer = resolve)));
    api.create.mockResolvedValue({
      path: "/work/shop",
      worktree_created: false,
      tmux_window: false,
    });
    await render(true);
    [...document.querySelectorAll<HTMLElement>('[role="dialog"] [role="radio"]')]
      .find((el) => el.textContent!.trim() === "iTerm2")!
      .click();
    flushSync();
    answer(settingsWith({ default_terminal: "tmux" }));
    await settle();
    startButton().click();
    await settle();
    expect(api.create).toHaveBeenCalledWith({
      folder: "/work/shop",
      terminal: "iterm",
      tmux: false,
    });
  });

  it("says the terminal cannot open here when the server answers 501", async () => {
    api.create.mockRejectedValue(new ApiError(501, "not implemented"));
    await render();
    startButton().click();
    await settle();
    expect(document.querySelector('[role="dialog"] [role="alert"]')!.textContent).toBe(
      "This terminal can't be opened on this machine. Choose another one.",
    );
    expect(onclose).not.toHaveBeenCalled();
  });

  it.each([
    [
      new ApiError(409, "the branch exists already", "branch_exists"),
      "This branch exists already. Leave the base branch empty to work on it.",
    ],
    [
      new ApiError(409, "the branch is checked out in another worktree", "branch_checked_out"),
      "This branch is checked out in another worktree. Pick another branch or work in that worktree.",
    ],
  ])("explains a branch the server would not start on (%s)", async (err, message) => {
    api.create.mockRejectedValue(err);
    await render(true);
    const [branch, base] = textInputs();
    setText(branch!, "feat/cart");
    setText(base!, "main");
    startButton().click();
    await settle();
    expect(document.querySelector('[role="dialog"] [role="alert"]')!.textContent).toBe(message);
    expect(onclose).not.toHaveBeenCalled();
  });

  it("still starts in a typed folder when the recent folders can't be listed", async () => {
    api.folders.mockRejectedValue(new ApiError(403, "only available to this machine's own app"));
    api.create.mockResolvedValue({
      path: "/srv/other",
      worktree_created: false,
      tmux_window: false,
    });
    await render();
    expect(document.querySelector('[role="dialog"]')!.textContent).toContain(
      "You can still type a path.",
    );
    await typeFolder("/srv/other");
    startButton().click();
    await settle();
    expect(api.create).toHaveBeenCalledWith({
      folder: "/srv/other",
      terminal: "builtin",
      tmux: false,
    });
  });
});
