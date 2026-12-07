// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { flushSync, mount, tick, unmount } from "svelte";
import type { LiveMetaRequest } from "../../api/generated/index";
import { ApiError } from "../../api/runtime.js";
import { liveSession } from "../../test-support/liveWork.js";

const { getMeta, putMeta } = vi.hoisted(() => ({
  getMeta: vi.fn(),
  putMeta: vi.fn<(path: { id: string }, body: LiveMetaRequest) => Promise<LiveMetaRequest>>(),
}));

vi.mock("../../api/generated/index", () => ({
  LiveService: { getApiV1LiveMeta: getMeta, putApiV1LiveSessionsByIdMeta: putMeta },
}));

const { default: LiveCard } = await import("./LiveCard.svelte");
const { liveMeta } = await import("../../stores/liveMeta.svelte.js");
const { liveControl } = await import("../../stores/liveControl.svelte.js");

const session = liveSession();
let component: ReturnType<typeof mount> | undefined;

beforeEach(() => {
  getMeta.mockReset();
  putMeta.mockReset();
  liveMeta.byId = {};
  liveMeta.editing = null;
});

afterEach(() => {
  if (component) unmount(component);
  component = undefined;
  document.body.innerHTML = "";
});

async function settle() {
  for (let i = 0; i < 3; i++) {
    await Promise.resolve();
    await tick();
  }
  flushSync();
}

function render() {
  component = mount(LiveCard, { target: document.body, props: { session, now: Date.now() } });
  flushSync();
}

const title = () => document.querySelector<HTMLElement>(".live-card__title")!;
const input = (label: string) =>
  document.querySelector<HTMLInputElement>(`.live-meta input[aria-label="${label}"]`)!;

function type(el: HTMLInputElement, value: string) {
  el.value = value;
  el.dispatchEvent(new Event("input", { bubbles: true }));
  flushSync();
}

function openEditor() {
  document.querySelector<HTMLButtonElement>('button[aria-label="Edit title"]')!.click();
  flushSync();
}

describe("title and description overrides", () => {
  it("shows a stored title and description in place of the session's own", async () => {
    getMeta.mockResolvedValue({
      meta: { [session.id]: { title: "Checkout", description: "Cart and payment" } },
    });
    await liveMeta.load(true);
    render();
    expect(title().textContent!.trim()).toBe("Checkout");
    expect(document.querySelector(".live-card__description")!.textContent).toBe("Cart and payment");
  });

  it("saves the edited title and description with PUT and shows them", async () => {
    putMeta.mockImplementation(async (_path, body) => body);
    render();
    openEditor();
    expect(title().closest<HTMLElement>(".live-card__heading")!.hidden).toBe(true);
    expect(input("Title").value).toBe("Add the cart page");

    type(input("Title"), "  Checkout  ");
    type(input("Description"), "Cart and payment");
    input("Title").dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
    await settle();

    expect(putMeta).toHaveBeenCalledWith(
      { id: session.id },
      { title: "Checkout", description: "Cart and payment" },
    );
    expect(document.querySelector(".live-meta")).toBeNull();
    expect(title().textContent!.trim()).toBe("Checkout");
  });

  it("keeps no override for an unchanged title, and Escape cancels", async () => {
    putMeta.mockImplementation(async (_path, body) => body);
    render();
    openEditor();
    type(input("Description"), "Cart");
    input("Title").dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
    await settle();
    expect(putMeta).toHaveBeenCalledWith({ id: session.id }, { title: "", description: "Cart" });

    openEditor();
    type(input("Title"), "Something else");
    input("Title").dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    flushSync();
    expect(putMeta).toHaveBeenCalledTimes(1);
    expect(document.querySelector(".live-meta")).toBeNull();
  });

  it("opens the editor from the pen without selecting the card, and gives focus back on close", () => {
    liveControl.select(null);
    render();
    const pen = document.querySelector<HTMLButtonElement>('button[aria-label="Edit title"]')!;
    pen.focus();
    pen.click();
    flushSync();
    expect(liveControl.selectedId).toBeNull();
    input("Title").focus();
    input("Title").dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    flushSync();
    expect(document.querySelector(".live-meta")).toBeNull();
    expect(document.activeElement).toBe(document.querySelector('button[aria-label="Edit title"]'));
  });

  it("neither saves nor cancels on the keys that confirm or drop an IME candidate", async () => {
    putMeta.mockImplementation(async (_path, body) => body);
    render();
    openEditor();
    type(input("Title"), "かーと");
    const ime = { bubbles: true, isComposing: true };
    input("Title").dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", ...ime }));
    input("Title").dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", ...ime }));
    // WebKit reports the confirming Enter as keyCode 229, not composing.
    input("Title").dispatchEvent(
      new KeyboardEvent("keydown", { key: "Enter", keyCode: 229, bubbles: true }),
    );
    await settle();
    expect(putMeta).not.toHaveBeenCalled();
    expect(document.querySelector(".live-meta")).not.toBeNull();

    input("Title").dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
    await settle();
    expect(putMeta).toHaveBeenCalledWith({ id: session.id }, { title: "かーと", description: "" });
  });

  it("keeps the editor open with the reason when saving fails", async () => {
    putMeta.mockRejectedValue(new ApiError(400, "title is longer than 200 characters"));
    render();
    openEditor();
    type(input("Title"), "Checkout");
    input("Title").dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
    await settle();
    expect(document.querySelector(".live-meta [role=alert]")!.textContent).toBe(
      "Couldn't save the title: title is longer than 200 characters",
    );
    expect(title().textContent!.trim()).toBe("Add the cart page");
  });

  it("offers no edit for a session without a transcript yet", () => {
    component = mount(LiveCard, {
      target: document.body,
      props: { session: liveSession({ id: "pid-4242" }), now: Date.now() },
    });
    flushSync();
    expect(document.querySelector('button[aria-label="Edit title"]')).toBeNull();
  });
});
