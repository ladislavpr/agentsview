// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it } from "vite-plus/test";
import type { LiveSession } from "../../api/generated/index";
import { registerLiveShortcuts, type LiveShortcutTarget } from "./liveShortcuts.js";

function session(id: string, status: LiveSession["status"] = "working"): LiveSession {
  return {
    id,
    pid: 1,
    cwd: "/w",
    project: "w",
    status,
    status_from_registry: true,
    preview: { assistant_is_newer: false, last_tools: [], message_count: 1 },
    pending_tool_use: status === "waiting",
    stale: false,
    orphaned: false,
    terminal: { app: "iterm", app_name: "iTerm2" },
  };
}

let sessions: LiveSession[];
let selected: string | null;
let stale: number;
let blocked: boolean;
let calls: string[];
let unregister: () => void;

const target: LiveShortcutTarget = {
  sessions: () => sessions,
  selectedId: () => selected,
  select: (id) => {
    selected = id;
    calls.push(`select ${id}`);
  },
  act: (s, action) => calls.push(`${action} ${s.id}`),
  reply: (s) => calls.push(`reply ${s.id}`),
  staleCount: () => stale,
  toggleHideStale: () => calls.push("toggle stale"),
  setViewMode: (mode) => calls.push(`view ${mode}`),
  newSession: () => calls.push("new session"),
  blocked: () => blocked,
};

/** Presses a key on `on` (the page by default); returns whether a handler
 * took it, which is what the app's global shortcuts check. */
function press(key: string, init: KeyboardEventInit = {}, on: Element = document.body): boolean {
  const event = new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true, ...init });
  on.dispatchEvent(event);
  return event.defaultPrevented;
}

beforeEach(() => {
  sessions = [session("a"), session("b", "waiting"), session("c", "idle")];
  selected = null;
  stale = 0;
  blocked = false;
  calls = [];
  unregister = registerLiveShortcuts(target);
});

afterEach(() => {
  unregister();
  document.body.innerHTML = "";
});

describe("Live view shortcuts", () => {
  it("selects a card by its number, and clears it with the same number", () => {
    expect(press("2")).toBe(true);
    expect(selected).toBe("b");
    expect(press("2")).toBe(true);
    expect(selected).toBeNull();
  });

  it("leaves a number with no card alone", () => {
    expect(press("7")).toBe(false);
    expect(calls).toEqual([]);
  });

  it("moves the selection with the arrows, wrapping at both ends", () => {
    press("ArrowUp");
    expect(selected).toBe("c");
    press("ArrowDown");
    expect(selected).toBe("a");
    press("ArrowRight");
    expect(selected).toBe("b");
    press("ArrowLeft");
    press("ArrowLeft");
    expect(selected).toBe("c");
  });

  it("acts on the selected session: Enter focuses, A approves, X rejects, R replies", () => {
    selected = "b";
    expect(press("Enter")).toBe(true);
    expect(press("a")).toBe(true);
    expect(press("x")).toBe(true);
    expect(press("r")).toBe(true);
    expect(calls).toEqual(["focus b", "approve b", "reject b", "reply b"]);
  });

  it("does not approve, reject or reply where the session cannot take it", () => {
    selected = "a"; // working
    expect(press("a")).toBe(false);
    expect(press("x")).toBe(false);
    expect(press("r")).toBe(false);
    selected = "c"; // idle: a reply, but no prompt to approve
    expect(press("a")).toBe(false);
    expect(press("r")).toBe(true);
    expect(calls).toEqual(["reply c"]);
  });

  it("needs a selection for the session keys", () => {
    expect(press("Enter")).toBe(false);
    expect(press("a")).toBe(false);
    expect(calls).toEqual([]);
  });

  it("opens the new session dialog with N, with or without a selection", () => {
    expect(press("n")).toBe(true);
    selected = "a";
    expect(press("n")).toBe(true);
    expect(calls).toEqual(["new session", "new session"]);
    blocked = true;
    expect(press("n")).toBe(false);
  });

  it("toggles stale sessions with S, and takes S even with none stale", () => {
    expect(press("s")).toBe(true);
    expect(calls).toEqual([]);
    stale = 2;
    expect(press("s")).toBe(true);
    expect(calls).toEqual(["toggle stale"]);
  });

  it("switches grid and list with Ctrl+1 and Ctrl+2 by key position", () => {
    expect(press("!", { ctrlKey: true, code: "Digit1" })).toBe(true);
    expect(press("2", { ctrlKey: true, code: "Digit2" })).toBe(true);
    expect(press("2", { metaKey: true, code: "Digit2" })).toBe(false);
    expect(calls).toEqual(["view grid", "view list"]);
  });

  it("clears the selection with Escape unless a menu took it first", () => {
    selected = "a";
    const menu = document.createElement("div");
    menu.addEventListener("keydown", (e) => e.preventDefault());
    document.body.append(menu);
    press("Escape", {}, menu);
    expect(selected).toBe("a");
    press("Escape");
    expect(selected).toBeNull();
  });

  it("ignores keys typed into a field", () => {
    selected = "b";
    const input = document.createElement("input");
    document.body.append(input);
    expect(press("a", {}, input)).toBe(false);
    expect(press("1", {}, input)).toBe(false);
    expect(press("Escape", {}, input)).toBe(false);
    expect(calls).toEqual([]);
    expect(selected).toBe("b");
  });

  it("ignores keys inside an open menu and while a modal is open", () => {
    const menu = document.createElement("div");
    menu.setAttribute("role", "menu");
    const item = document.createElement("button");
    menu.append(item);
    document.body.append(menu);
    expect(press("1", {}, item)).toBe(false);
    expect(press("ArrowDown", {}, item)).toBe(false);

    blocked = true;
    expect(press("1")).toBe(false);
    expect(calls).toEqual([]);
  });

  it("leaves Enter on a focused button to the button", () => {
    selected = "a";
    const btn = document.createElement("button");
    document.body.append(btn);
    expect(press("Enter", {}, btn)).toBe(false);
    expect(calls).toEqual([]);
  });

  it("runs ahead of the app's document shortcuts, which then see the key as taken", () => {
    // The app's global handler (utils/keyboard.ts) listens on the document
    // and skips a key whose default is already prevented.
    const takenWhenSeen: boolean[] = [];
    const appShortcut = (e: KeyboardEvent) => takenWhenSeen.push(e.defaultPrevented);
    document.addEventListener("keydown", appShortcut);
    press("s");
    press("q");
    document.removeEventListener("keydown", appShortcut);
    expect(takenWhenSeen).toEqual([true, false]);
  });
});
