// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { flushSync, mount, unmount } from "svelte";
import type { LiveSession } from "../../api/generated/index";
import { ApiError } from "../../api/runtime.js";
import { liveControl } from "../../stores/liveControl.svelte.js";
import LiveCard from "./LiveCard.svelte";
import LiveRow from "./LiveRow.svelte";

const focus = vi.hoisted(() => vi.fn());
const key = vi.hoisted(() => vi.fn());
const text = vi.hoisted(() => vi.fn());
const raise = vi.hoisted(() => vi.fn());

vi.mock("../../api/generated/index", () => ({
  LiveService: {
    postApiV1LiveSessionsByIdFocus: focus,
    postApiV1LiveSessionsByIdKey: key,
    postApiV1LiveSessionsByIdText: text,
    postApiV1LiveSessionsByIdRaise: raise,
  },
}));

let component: ReturnType<typeof mount> | undefined;
let serial = 0;

function session(overrides: Partial<LiveSession> = {}): LiveSession {
  serial++;
  return {
    // A fresh id per test: the action state is kept per session.
    id: `5f0c1d2e-0000-4000-8000-${String(serial).padStart(12, "0")}`,
    pid: 7000 + serial,
    cwd: "/work/shop",
    project: "shop",
    status: "working",
    status_from_registry: true,
    title: "Fix the login",
    preview: { assistant_is_newer: false, last_tools: [], message_count: 3 },
    pending_tool_use: false,
    stale: false,
    orphaned: false,
    terminal: { app: "iterm", app_name: "iTerm2" },
    ...overrides,
  };
}

function render(s: LiveSession, as: "card" | "row" = "card") {
  component = mount(as === "card" ? LiveCard : LiveRow, {
    target: document.body,
    props: { session: s, now: Date.now() },
  });
  flushSync();
  return document.querySelector<HTMLElement>("[data-live-session]")!;
}

function button(root: HTMLElement, label: string): HTMLButtonElement {
  const found = [...root.querySelectorAll<HTMLButtonElement>("button")].find(
    (b) => b.textContent?.trim() === label || b.getAttribute("aria-label") === label,
  );
  if (!found) throw new Error(`no button ${label}`);
  return found;
}

const settle = () =>
  vi.waitFor(() => expect(document.querySelector("[aria-busy='true']")).toBeNull());

beforeEach(() => {
  focus.mockReset().mockResolvedValue(undefined);
  key.mockReset().mockResolvedValue(undefined);
  text.mockReset().mockResolvedValue(undefined);
  raise.mockReset().mockResolvedValue(undefined);
});

afterEach(() => {
  if (component) unmount(component);
  component = undefined;
  liveControl.select(null);
  document.body.innerHTML = "";
});

describe("live card actions", () => {
  it("focuses the session's terminal and confirms it", async () => {
    const s = session();
    const card = render(s);
    expect(card.textContent).not.toContain("Approve");
    expect(card.querySelector("input")).toBeNull();

    button(card, "Focus terminal").click();
    await vi.waitFor(() => expect(button(card, "Sent")).toBeTruthy());
    expect(focus).toHaveBeenCalledExactlyOnceWith({ id: s.id });
    expect(key).not.toHaveBeenCalled();
    // Acting on a card leaves the selection alone (a raise would follow).
    expect(liveControl.selectedId).toBeNull();
  });

  it("approves with Return and rejects with Escape at a waiting prompt", async () => {
    const s = session({ status: "waiting", pending_tool_use: true });
    const card = render(s);

    button(card, "Approve").click();
    await vi.waitFor(() => expect(key).toHaveBeenCalledTimes(1));
    expect(key).toHaveBeenLastCalledWith({ id: s.id }, { key: "return" });
    await settle();

    button(card, "Reject").click();
    await vi.waitFor(() => expect(key).toHaveBeenCalledTimes(2));
    expect(key).toHaveBeenLastCalledWith({ id: s.id }, { key: "escape" });
  });

  it("shows the server's reason when the terminal refuses", async () => {
    focus.mockRejectedValueOnce(new ApiError(409, "no known terminal shows this session"));
    const card = render(session());

    button(card, "Focus terminal").click();
    const alert = await vi.waitFor(() => {
      const el = card.querySelector('[role="alert"]');
      expect(el).not.toBeNull();
      return el!;
    });
    expect(alert.textContent).toBe(
      "Couldn't focus the terminal: no known terminal shows this session",
    );
    expect(button(card, "Focus terminal").getAttribute("aria-busy")).not.toBe("true");
  });

  it("says the session is gone when the server no longer knows it", async () => {
    key.mockRejectedValueOnce(new ApiError(404, "no running session has this ID"));
    const card = render(session({ status: "waiting", pending_tool_use: true }));

    button(card, "Approve").click();
    await vi.waitFor(() =>
      expect(card.querySelector('[role="alert"]')?.textContent).toBe(
        "This session is no longer running.",
      ),
    );
  });

  it("types a reply into a session waiting for one and clears the box", async () => {
    const s = session({ status: "waiting", pending_tool_use: false });
    const card = render(s);
    const input = card.querySelector<HTMLInputElement>('input[aria-label="Reply to the session"]')!;
    input.value = "  use the staging database ";
    input.dispatchEvent(new Event("input", { bubbles: true }));
    flushSync();

    input.form!.requestSubmit();
    await vi.waitFor(() => expect(text).toHaveBeenCalledTimes(1));
    expect(text).toHaveBeenCalledWith({ id: s.id }, { text: "use the staging database" });
    await vi.waitFor(() => expect(input.value).toBe(""));
  });

  it("keeps the reply when the server rejects it", async () => {
    text.mockRejectedValueOnce(
      new ApiError(400, "invalid text: it must be non-empty and contain no control characters"),
    );
    const card = render(session({ status: "waiting" }));
    const input = card.querySelector<HTMLInputElement>("input")!;
    input.value = "a\tb";
    input.dispatchEvent(new Event("input", { bubbles: true }));
    input.form!.requestSubmit();

    await vi.waitFor(() =>
      expect(card.querySelector('[role="alert"]')?.textContent).toBe(
        "Couldn't send the reply: invalid text: it must be non-empty and contain no control characters",
      ),
    );
    expect(input.value).toBe("a\tb");
  });

  it("offers the reply box of an idle session once its card is selected", () => {
    const s = session({ status: "idle" });
    const card = render(s);
    expect(card.querySelector("input")).toBeNull();

    liveControl.select(s.id);
    flushSync();
    expect(card.querySelector("input")).not.toBeNull();
  });

  it("offers no reply box to a working session even when selected", () => {
    const s = session({ status: "working" });
    const card = render(s);
    liveControl.select(s.id);
    flushSync();
    expect(card.querySelector("input")).toBeNull();
  });

  it("acts from a list row too, with the failure on its own line", async () => {
    key.mockRejectedValueOnce(new ApiError(409, "the session has ended"));
    const s = session({ status: "waiting", pending_tool_use: true });
    const row = render(s, "row");

    button(row, "Reject").click();
    await vi.waitFor(() =>
      expect(row.querySelector(".live-row__error")?.textContent).toBe(
        "Couldn't reject: the session has ended",
      ),
    );
    expect(key).toHaveBeenCalledWith({ id: s.id }, { key: "escape" });
  });
});
