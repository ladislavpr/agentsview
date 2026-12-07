// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { flushSync, mount, tick, unmount } from "svelte";
import type { LiveSession } from "../../api/generated/index";
import { ApiError } from "../../api/runtime.js";
import { liveSession, prStatus, sessionPr, work } from "../../test-support/liveWork.js";
import { MERGE_CONFIRM_MS, MERGE_MIN_CONFIRM_MS } from "./liveWork.js";

const { nextAction } = vi.hoisted(() => ({ nextAction: vi.fn() }));

vi.mock("../../api/generated/index", () => ({
  LiveService: { postApiV1LiveSessionsByIdNextAction: nextAction },
}));

const { default: LiveWorkChips } = await import("./LiveWorkChips.svelte");
const { default: LiveNextActions } = await import("./LiveNextActions.svelte");

let component: ReturnType<typeof mount> | undefined;
// Each test gets its own session: the next-action store keeps per-session
// state across tests.
let seq = 0;

function freshSession(overrides: Partial<LiveSession> = {}): LiveSession {
  seq += 1;
  return liveSession({
    id: `0b6c3a52-1111-4222-8333-9444555566${String(seq).padStart(2, "0")}`,
    ...overrides,
  });
}

beforeEach(() => {
  nextAction.mockReset();
  nextAction.mockResolvedValue(undefined);
});

afterEach(() => {
  if (component) unmount(component);
  component = undefined;
  document.body.innerHTML = "";
  vi.useRealTimers();
});

function renderChips(session: LiveSession) {
  component = mount(LiveWorkChips, { target: document.body, props: { session } });
  flushSync();
}

function renderActions(session: LiveSession) {
  component = mount(LiveNextActions, { target: document.body, props: { session } });
  flushSync();
}

const ARROW = '[aria-label^="Choose what to fix"]';

/** The steps' buttons, without the arrow that opens a fix's list. */
function buttons(): HTMLButtonElement[] {
  return [...document.querySelectorAll<HTMLButtonElement>(`.live-next button:not(${ARROW})`)];
}

function button(index: number): HTMLButtonElement {
  const found = buttons()[index];
  if (!found) throw new Error(`no button ${index}`);
  return found;
}

async function settle() {
  await Promise.resolve();
  await tick();
  flushSync();
}

describe("LiveWorkChips", () => {
  it("shows the repo, branch, worktree marker and changes", () => {
    renderChips(
      freshSession({
        work: work({
          root: "/work/shop-feat-cart",
          main_worktree: "/work/shop",
          changes: [
            {
              path: "/work/shop-feat-cart",
              name: "shop",
              own_files: ["a.ts"],
              other_files: 2,
              other_paths: [],
            },
          ],
        }),
      }),
    );
    const text = document.querySelector(".live-work")!.textContent!;
    expect(text).toContain("shop");
    expect(text).toContain("feat/cart");
    expect(text).toContain("worktree");
    expect(text).toContain("3 uncommitted");
  });

  it("asks an idle session to commit the files it edited in that repo", async () => {
    const s = freshSession({
      work: work({
        changes: [
          {
            path: "/work/shop",
            name: "shop",
            own_files: ["a.ts"],
            other_files: 0,
            other_paths: [],
          },
        ],
      }),
    });
    renderChips(s);
    const chip = document.querySelector<HTMLButtonElement>("button.live-changes")!;
    expect(chip.getAttribute("aria-label")).toContain("click to ask it to commit them");
    chip.click();
    await settle();
    expect(nextAction).toHaveBeenCalledWith({ id: s.id }, { kind: "commit", target: "/work/shop" });
    expect(document.querySelector("button.live-changes")!.textContent).toContain("Sent");
  });

  function othersOnly(otherFiles: number, otherPaths: string[]) {
    return freshSession({
      work: work({
        changes: [
          {
            path: "/work/shop",
            name: "shop",
            own_files: [],
            other_files: otherFiles,
            other_paths: otherPaths,
          },
        ],
      }),
    });
  }

  function confirmButton(): HTMLButtonElement | undefined {
    return [...document.querySelectorAll<HTMLButtonElement>("button")].find(
      (b) => b.textContent!.trim() === "Ask it to commit",
    );
  }

  it("lists changes the session did not edit and asks before it commits them all", async () => {
    const s = othersOnly(2, ["test", "build/"]);
    renderChips(s);
    const chip = document.querySelector<HTMLButtonElement>("button.live-changes")!;
    expect(chip.getAttribute("aria-label")).toContain("click to review them and ask it to commit");
    chip.click();
    flushSync();
    expect(nextAction).not.toHaveBeenCalled();
    const dialog = document.querySelector<HTMLElement>(".live-commit-all")!;
    expect([...dialog.querySelectorAll("li")].map((li) => li.textContent!.trim())).toEqual([
      "test",
      "build/",
    ]);
    expect(dialog.textContent).toContain("Uncommitted files in /work/shop: 2.");
    confirmButton()!.click();
    await settle();
    // The server asks the session only while these are still the changes.
    expect(nextAction).toHaveBeenCalledWith(
      { id: s.id },
      { kind: "commit_all", target: "/work/shop", paths: ["test", "build/"] },
    );
    expect(document.querySelector(".live-commit-all")).toBeNull();
  });

  it("does not offer to commit them all when the list cannot name every file", () => {
    renderChips(othersOnly(3, ["test", "build/"]));
    document.querySelector<HTMLButtonElement>("button.live-changes")!.click();
    flushSync();
    const dialog = document.querySelector<HTMLElement>(".live-commit-all")!;
    expect([...dialog.querySelectorAll("li")].map((li) => li.textContent!.trim())).toEqual([
      "test",
      "build/",
      "and 1 more",
    ]);
    expect(dialog.textContent).toContain("commit these changes yourself");
    expect(confirmButton()).toBeUndefined();
  });

  it("sends nothing when the review of changes it did not edit is cancelled", () => {
    renderChips(
      freshSession({
        work: work({
          changes: [
            { path: "/work/shop", name: "shop", own_files: [], other_files: 1, other_paths: ["x"] },
          ],
        }),
      }),
    );
    document.querySelector<HTMLButtonElement>("button.live-changes")!.click();
    flushSync();
    [...document.querySelectorAll<HTMLButtonElement>("button")]
      .find((b) => b.textContent!.trim() === "Cancel")!
      .click();
    flushSync();
    expect(document.querySelector(".live-commit-all")).toBeNull();
    expect(nextAction).not.toHaveBeenCalled();
  });

  it("only shows the changes in the session header, where a failed commit could not show", async () => {
    const { default: LiveSessionWork } = await import("./LiveSessionWork.svelte");
    const { liveSessions } = await import("../../stores/live.svelte.js");
    const s = freshSession({
      work: work({
        changes: [
          {
            path: "/work/shop",
            name: "shop",
            own_files: ["a.ts"],
            other_files: 0,
            other_paths: [],
          },
        ],
      }),
    });
    liveSessions.sessions = [s];
    try {
      component = mount(LiveSessionWork, { target: document.body, props: { sessionId: s.id } });
      flushSync();
      expect(document.querySelector("button.live-changes")).toBeNull();
      const chip = document.querySelector<HTMLElement>("span.live-changes")!;
      expect(chip.getAttribute("aria-label")).toBe(
        "1 uncommitted. 1 uncommitted file this session edited: a.ts",
      );
      chip.click();
      await settle();
      expect(nextAction).not.toHaveBeenCalled();
    } finally {
      liveSessions.sessions = [];
    }
  });

  it("offers no commit while the session works", () => {
    renderChips(
      freshSession({
        status: "working",
        work: work({
          changes: [
            {
              path: "/work/shop",
              name: "shop",
              own_files: ["a.ts"],
              other_files: 0,
              other_paths: [],
            },
          ],
        }),
      }),
    );
    expect(document.querySelector("button.live-changes")).toBeNull();
    const chip = document.querySelector("span.live-changes")!;
    expect(chip.getAttribute("aria-label")).toContain("commit available when the session is idle");
  });

  it("folds merged pull requests into one chip that shows them on click", () => {
    renderChips(
      freshSession({
        work: work({
          prs: [
            sessionPr(),
            sessionPr({
              url: "https://github.com/acme/shop/pull/3",
              label: "shop#3",
              hidden: true,
              status: prStatus({ state: "MERGED" }),
            }),
          ],
        }),
      }),
    );
    const badges = () => [...document.querySelectorAll<HTMLAnchorElement>("a.live-pr")];
    expect(badges().map((a) => a.href)).toEqual(["https://github.com/acme/shop/pull/7"]);
    const more = document.querySelector<HTMLButtonElement>(".live-work__more")!;
    expect(more.textContent).toBe("+1 merged");
    more.click();
    flushSync();
    expect(badges().map((a) => a.dataset.tone)).toEqual(["passing", "merged"]);
    expect(document.querySelector(".live-work__more")).toBeNull();
  });
});

describe("LiveNextActions", () => {
  it("disables every step with the reason while the session is not idle", () => {
    renderActions(
      freshSession({
        status: "working",
        work: work({
          unpushed: [{ path: "/work/shop", name: "shop", branch: "feat/cart" }],
          prs: [sessionPr({ fixes: [{ kind: "conflicts", blocking: true }] })],
        }),
      }),
    );
    expect(buttons()).toHaveLength(2);
    const reason = document.querySelector(".live-next__reason")!;
    expect(reason.textContent).toBe("These steps are available when the session is idle.");
    for (const b of buttons()) {
      expect(b.disabled).toBe(true);
      expect(b.getAttribute("aria-describedby")).toBe(reason.id);
    }
    // What to fix can still be chosen meanwhile.
    expect(document.querySelector<HTMLButtonElement>(ARROW)!.disabled).toBe(false);
  });

  it("opens a pull request for an unpushed branch", async () => {
    const s = freshSession({
      work: work({ unpushed: [{ path: "/work/shop", name: "shop", branch: "feat/cart" }] }),
    });
    renderActions(s);
    const open = button(0);
    expect(open.textContent).toContain("Open PR");
    open.click();
    await settle();
    expect(nextAction).toHaveBeenCalledWith(
      { id: s.id },
      { kind: "open_pr", target: "/work/shop" },
    );
  });

  it("marks a fix that blocks the merge and lists every fix in its title", async () => {
    const pr = sessionPr({
      fixes: [
        { kind: "failing_checks", blocking: true, count: 1 },
        { kind: "unresolved_threads", blocking: false, count: 2 },
      ],
    });
    const s = freshSession({ work: work({ prs: [pr] }) });
    renderActions(s);
    const fix = button(0);
    expect(fix.className).toContain("danger");
    expect(fix.title).toBe(
      "Ask the session to work on shop#7: fix the 1 failing check (blocks the merge);" +
        " address the 2 unresolved review threads (needs attention)",
    );
    fix.click();
    await settle();
    expect(nextAction).toHaveBeenCalledWith({ id: s.id }, { kind: "fix_pr", target: pr.url });
  });

  it("says why the server refused the step", async () => {
    nextAction.mockRejectedValueOnce(new ApiError(409, "busy", "not_idle"));
    renderActions(
      freshSession({ work: work({ unpushed: [{ path: "/work/shop", name: "shop" }] }) }),
    );
    button(0).click();
    await settle();
    expect(document.querySelector('.live-next [role="alert"]')!.textContent).toBe(
      "The session is busy: it takes a request only while idle at its prompt.",
    );
  });

  it.each([
    [
      new ApiError(409, "the session's work was read too long ago", "stale_work"),
      "The pull request's status is being refreshed. Try again in a moment.",
    ],
    [
      new ApiError(403, "only available to this machine's own app"),
      "This is only available on this computer: open agentsview at localhost on the machine it runs on.",
    ],
  ])("explains a pull request step the server refused (%s)", async (err, message) => {
    nextAction.mockRejectedValueOnce(err);
    const pr = sessionPr({ fixes: [{ kind: "conflicts", blocking: true }] });
    const s = freshSession({ work: work({ prs: [pr] }) });
    renderActions(s);
    button(0).click();
    await settle();
    expect(nextAction).toHaveBeenCalledWith({ id: s.id }, { kind: "fix_pr", target: pr.url });
    expect(document.querySelector('.live-next [role="alert"]')!.textContent).toBe(message);
  });

  it("merges only on a second, separate click", async () => {
    vi.useFakeTimers({ toFake: ["Date", "setTimeout", "clearTimeout"] });
    const pr = sessionPr({ ready_to_merge: true });
    const s = freshSession({ work: work({ prs: [pr] }) });
    renderActions(s);
    const merge = () => button(0);
    expect(merge().textContent).toContain("Merge");

    merge().dispatchEvent(new MouseEvent("click", { bubbles: true, detail: 1 }));
    flushSync();
    expect(merge().textContent).toContain("Confirm merge");
    // The second half of a double click is not a decision.
    merge().dispatchEvent(new MouseEvent("click", { bubbles: true, detail: 2 }));
    flushSync();
    expect(nextAction).not.toHaveBeenCalled();

    vi.advanceTimersByTime(MERGE_MIN_CONFIRM_MS);
    merge().dispatchEvent(new MouseEvent("click", { bubbles: true, detail: 1 }));
    await settle();
    expect(nextAction).toHaveBeenCalledWith({ id: s.id }, { kind: "merge_pr", target: pr.url });
  });

  it("disarms the merge after a while", () => {
    vi.useFakeTimers({ toFake: ["Date", "setTimeout", "clearTimeout"] });
    renderActions(freshSession({ work: work({ prs: [sessionPr({ ready_to_merge: true })] }) }));
    button(0).dispatchEvent(new MouseEvent("click", { bubbles: true, detail: 1 }));
    flushSync();
    vi.advanceTimersByTime(MERGE_CONFIRM_MS);
    flushSync();
    expect(button(0).textContent).not.toContain("Confirm");
    button(0).dispatchEvent(new MouseEvent("click", { bubbles: true, detail: 1 }));
    flushSync();
    expect(nextAction).not.toHaveBeenCalled();
  });
});

describe("pull request actions by their badges", () => {
  const second = "https://github.com/acme/shop/pull/8";

  function renderCard(session: LiveSession) {
    component = mount(LiveWorkChips, {
      target: document.body,
      props: { session, prActions: true },
    });
    flushSync();
  }

  /** The badges and buttons of the work line, in order. */
  function line(): string[] {
    return [
      ...document.querySelectorAll<HTMLElement>(
        `.live-work__line .live-pr__label, .live-work__line button:not(${ARROW})`,
      ),
    ].map((el) => el.textContent!.trim());
  }

  it("puts each pull request's Fix and Merge right after its badge", () => {
    renderCard(
      freshSession({
        work: work({
          prs: [
            sessionPr({ fixes: [{ kind: "conflicts", blocking: true }] }),
            sessionPr({ url: second, label: "shop#8", ready_to_merge: true }),
          ],
        }),
      }),
    );
    expect(line()).toEqual(["shop#7", "Fix PR", "shop#8", "Merge"]);
  });

  it("leaves them out of the steps under the card, which still says why they are off", () => {
    const s = freshSession({
      status: "working",
      work: work({ prs: [sessionPr({ fixes: [{ kind: "conflicts", blocking: true }] })] }),
    });
    component = mount(LiveNextActions, {
      target: document.body,
      props: { session: s, prsInline: true },
    });
    flushSync();
    expect(buttons()).toHaveLength(0);
    expect(document.querySelector(".live-next__reason")!.textContent).toBe(
      "These steps are available when the session is idle.",
    );
  });

  it("asks for only the fixes left checked", async () => {
    const pr = sessionPr({
      fixes: [
        { kind: "conflicts", blocking: true },
        { kind: "failing_checks", blocking: true, count: 2 },
        { kind: "unresolved_threads", blocking: false, count: 1 },
      ],
    });
    const s = freshSession({ work: work({ prs: [pr] }) });
    renderCard(s);
    const arrow = document.querySelector<HTMLButtonElement>(ARROW)!;
    // Named after its pull request: a card may show several.
    expect(arrow.getAttribute("aria-label")).toBe(`Choose what to fix in ${pr.label}`);
    expect(arrow.getAttribute("aria-expanded")).toBe("false");
    arrow.click();
    flushSync();
    const boxes = [
      ...document.querySelectorAll<HTMLInputElement>('.live-fix__list input[type="checkbox"]'),
    ];
    expect(boxes.map((b) => b.checked)).toEqual([true, true, true]);
    boxes[1]!.click();
    flushSync();

    const sendChosen = [
      ...document.querySelectorAll<HTMLButtonElement>(".live-fix__list button"),
    ].at(-1)!;
    expect(sendChosen.textContent).toContain("Send 2 of 3");
    sendChosen.focus();
    sendChosen.click();
    await settle();
    expect(nextAction).toHaveBeenCalledWith(
      { id: s.id },
      { kind: "fix_pr", target: pr.url, fixes: ["conflicts", "unresolved_threads"] },
    );
    // Sent: the list closes, its focus moves to the arrow, and the next
    // fixes start checked again.
    await settle();
    expect(document.querySelector(".live-fix__list")).toBeNull();
    expect(document.activeElement).toBe(document.querySelector(ARROW));
    document.querySelector<HTMLButtonElement>(ARROW)!.click();
    flushSync();
    expect(
      [
        ...document.querySelectorAll<HTMLInputElement>('.live-fix__list input[type="checkbox"]'),
      ].map((b) => b.checked),
    ).toEqual([true, true, true]);
  });

  it("asks for every fix, by name none, when all are checked", async () => {
    const pr = sessionPr({
      fixes: [
        { kind: "conflicts", blocking: true },
        { kind: "changes_requested", blocking: false },
      ],
    });
    const s = freshSession({ work: work({ prs: [pr] }) });
    renderCard(s);
    [...document.querySelectorAll<HTMLButtonElement>(".split-button button")][0]!.click();
    await settle();
    expect(nextAction).toHaveBeenCalledWith({ id: s.id }, { kind: "fix_pr", target: pr.url });
  });

  it("sends nothing once every fix is unchecked", () => {
    const pr = sessionPr({
      fixes: [
        { kind: "conflicts", blocking: true },
        { kind: "changes_requested", blocking: false },
      ],
    });
    renderCard(freshSession({ work: work({ prs: [pr] }) }));
    document.querySelector<HTMLButtonElement>(ARROW)!.click();
    flushSync();
    for (const box of document.querySelectorAll<HTMLInputElement>(
      '.live-fix__list input[type="checkbox"]',
    )) {
      box.click();
    }
    flushSync();
    const fix = [...document.querySelectorAll<HTMLButtonElement>(".split-button button")][0]!;
    expect(fix.disabled).toBe(true);
    expect(document.querySelector<HTMLButtonElement>(".live-fix__list button")!.disabled).toBe(
      true,
    );
    expect(nextAction).not.toHaveBeenCalled();
  });

  it("offers the list for a single fix too", () => {
    renderCard(
      freshSession({
        work: work({ prs: [sessionPr({ fixes: [{ kind: "conflicts", blocking: true }] })] }),
      }),
    );
    document.querySelector<HTMLButtonElement>(ARROW)!.click();
    flushSync();
    const boxes = document.querySelectorAll<HTMLInputElement>(
      '.live-fix__list input[type="checkbox"]',
    );
    expect(boxes).toHaveLength(1);
    expect(boxes[0]!.checked).toBe(true);
  });
});
