// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { createRawSnippet, flushSync, mount, unmount } from "svelte";
import type { LiveSession, LiveptyInfo } from "../../api/generated/index";
import { ApiError } from "../../api/runtime.js";
import type { TerminalSocketOptions } from "../../live/terminalSocket.js";
import { liveSessions } from "../../stores/live.svelte.js";
import { sessionTerminal } from "../../stores/sessionTerminal.svelte.js";
import SessionTerminalView from "./SessionTerminalView.svelte";

const resume = vi.hoisted(() => vi.fn());
const focus = vi.hoisted(() => vi.fn());
const sockets = vi.hoisted(() => [] as TerminalSocketOptions[]);

vi.mock("../../api/generated/index", () => ({
  SessionsService: { postApiV1SessionsByIdResume: resume },
  LiveService: { postApiV1LiveSessionsByIdFocus: focus },
}));
// The pane's xterm draws on a canvas jsdom lacks; its own test covers it.
vi.mock("@xterm/xterm", () => ({
  Terminal: class {
    options: Record<string, unknown> = {};
    cols = 80;
    rows = 24;
    loadAddon() {}
    open() {}
    write() {}
    focus() {}
    attachCustomKeyEventHandler() {}
    onData() {
      return { dispose() {} };
    }
    onResize() {
      return { dispose() {} };
    }
    dispose() {}
  },
}));
vi.mock("@xterm/addon-fit", () => ({
  FitAddon: class {
    fit() {}
  },
}));
vi.mock("@xterm/addon-webgl", () => ({
  WebglAddon: class {
    onContextLoss() {}
    dispose() {}
  },
}));
vi.mock("../../live/terminalSocket.js", () => ({
  connectTerminal: (options: TerminalSocketOptions) => {
    sockets.push(options);
    return { input() {}, resize() {}, dispose() {} };
  },
}));

let serial = 0;
let sessionId = "";
let component: ReturnType<typeof mount> | undefined;

function live(terminal: LiveSession["terminal"]): LiveSession {
  return {
    id: sessionId,
    pid: 7000 + serial,
    cwd: "/work/shop",
    project: "shop",
    status: "idle",
    status_from_registry: true,
    title: "Fix the login",
    preview: { assistant_is_newer: false, last_tools: [], message_count: 3 },
    pending_tool_use: false,
    stale: false,
    orphaned: false,
    terminal,
  };
}

const info = (id: string, exited = false): LiveptyInfo => ({
  id,
  pid: 10,
  tty: "/dev/ttys009",
  cwd: "/work/shop",
  title: "claude",
  started_at: "2026-12-03T10:00:00Z",
  exited,
  exit_code: 0,
  end: 0,
});

function render(agent: string | undefined = "claude") {
  component = mount(SessionTerminalView, {
    target: document.body,
    props: {
      sessionId,
      agent,
      transcript: createRawSnippet(() => ({
        render: () => `<p data-testid="transcript">messages</p>`,
      })),
    },
  });
  flushSync();
}

const q = (selector: string) => document.body.querySelector(selector);
const text = () => document.body.textContent ?? "";
function button(name: string): HTMLButtonElement {
  const found = Array.from(document.body.querySelectorAll("button")).find(
    (b) => b.textContent?.trim() === name || b.getAttribute("aria-label") === name,
  );
  if (!found) throw new Error(`no button ${name}`);
  return found;
}

beforeEach(() => {
  serial++;
  sessionId = `5f0c1d2e-0000-4000-8000-${String(serial).padStart(12, "0")}`;
  liveSessions.sessions = [];
  sockets.length = 0;
  resume.mockReset();
  focus.mockReset();
});

afterEach(() => {
  if (component) unmount(component);
  component = undefined;
});

describe("SessionTerminalView", () => {
  it("shows only the transcript for a session that does not run", () => {
    render();
    expect(q("[data-testid='transcript']")).not.toBeNull();
    expect(q("[role='radiogroup'], .kit-segmented")).toBeNull();
  });

  it("offers the terminal of a session in a built-in terminal, transcript first", () => {
    liveSessions.sessions = [
      live({ app: "builtin", app_name: "Built-in terminal", id: "t1", tty: "/dev/ttys010" }),
    ];
    render();
    expect(q("[data-testid='transcript']")).not.toBeNull();
    expect(sockets).toHaveLength(0);
    button("Terminal").click();
    flushSync();
    expect(q("[data-testid='transcript']")).toBeNull();
    expect(q("[role='region'][aria-label='Session terminal']")).not.toBeNull();
    expect(sockets.map((s) => s.id)).toEqual(["t1"]);
  });

  it("keeps the terminal attached, hidden, while the transcript shows", () => {
    liveSessions.sessions = [
      live({ app: "builtin", app_name: "Built-in terminal", id: "t31", tty: "/dev/ttys010" }),
    ];
    sessionTerminal.setView(sessionId, "terminal");
    render();
    expect(sockets.map((s) => s.id)).toEqual(["t31"]);

    button("Transcript").click();
    flushSync();
    expect(q("[data-testid='transcript']")).not.toBeNull();
    const pane = q("[role='region'][aria-label='Session terminal']");
    expect(pane?.closest("[hidden]")).not.toBeNull();

    button("Terminal").click();
    flushSync();
    expect(q("[data-testid='transcript']")).toBeNull();
    // The same pane shows again: no second socket, no replay.
    expect(q("[role='region'][aria-label='Session terminal']")).toBe(pane);
    expect(pane?.closest("[hidden]")).toBeNull();
    expect(sockets.map((s) => s.id)).toEqual(["t31"]);
  });

  it("stays attached while the live index sends new snapshots of the session", () => {
    const snapshot = () => [
      live({ app: "builtin", app_name: "Built-in terminal", id: "t1", tty: "/dev/ttys010" }),
    ];
    liveSessions.sessions = snapshot();
    sessionTerminal.setView(sessionId, "terminal");
    render();
    liveSessions.sessions = snapshot();
    flushSync();
    liveSessions.sessions = snapshot();
    flushSync();
    expect(sockets.map((s) => s.id)).toEqual(["t1"]);
  });

  it("says a session runs in another terminal and focuses it from there", async () => {
    liveSessions.sessions = [live({ app: "iterm", app_name: "iTerm2", tty: "/dev/ttys001" })];
    focus.mockResolvedValue({});
    sessionTerminal.setView(sessionId, "terminal");
    render();
    expect(text()).toContain("Runs in another terminal");
    expect(text()).toContain("It runs in iTerm2.");
    button("Focus terminal").click();
    await vi.waitFor(() => expect(focus).toHaveBeenCalledExactlyOnceWith({ id: sessionId }));
    expect(sockets).toHaveLength(0);
  });

  it("shows a terminal that ended before it attached as ended, and resumes it again", async () => {
    resume.mockResolvedValueOnce({ launched: true, terminal_id: "t1", command: "" });
    await sessionTerminal.resumeHere(sessionId);
    render();
    expect(sockets.map((s) => s.id)).toEqual(["t1"]);
    sockets[0]!.onHello?.(info("t1", true), true);
    flushSync();
    expect(q("[role='region'][aria-label='Session terminal']")).toBeNull();
    expect(text()).toContain("The session ended");
    expect(text()).toContain("Its terminal has closed.");

    resume.mockResolvedValueOnce({ launched: true, terminal_id: "t2", command: "" });
    button("Resume here").click();
    await vi.waitFor(() => expect(sockets.map((s) => s.id)).toEqual(["t1", "t2"]));
    expect(resume).toHaveBeenLastCalledWith({ id: sessionId }, { opener_id: "builtin" });
  });

  it("keeps a terminal that ended while it showed, with Resume here above it", () => {
    sessionTerminal.show(sessionId, "t5");
    render();
    sockets[0]!.onHello?.(info("t5"), true);
    sockets[0]!.onExit(0);
    flushSync();
    expect(q("[role='region'][aria-label='Session terminal']")).not.toBeNull();
    expect(q("[role='status']")?.textContent).toContain("The session ended");
    expect(button("Resume here")).toBeDefined();
  });

  it("keeps a terminal of the live index that ended while it showed until the user leaves", () => {
    // The store marks terminals ended by id across tests: one no other ends.
    liveSessions.sessions = [
      live({ app: "builtin", app_name: "Built-in terminal", id: "t21", tty: "/dev/ttys010" }),
    ];
    sessionTerminal.setView(sessionId, "terminal");
    render();
    sockets[0]!.onHello?.(info("t21"), true);
    sockets[0]!.onExit(0);
    // The session ended, so the live index drops it.
    liveSessions.sessions = [];
    flushSync();
    expect(q("[role='region'][aria-label='Session terminal']")).not.toBeNull();
    expect(q("[role='status']")?.textContent).toContain("The session ended");
    expect(button("Transcript")).toBeDefined();

    // Leaving the session and coming back shows the transcript alone.
    unmount(component!);
    component = undefined;
    render();
    expect(q("[data-testid='transcript']")).not.toBeNull();
    expect(q("[role='region'][aria-label='Session terminal']")).toBeNull();
    expect(() => button("Terminal")).toThrow();
  });

  it("looks for the terminal when Resume here finds the session just resumed", async () => {
    sessionTerminal.show(sessionId, "t1");
    sessionTerminal.markEnded("t1");
    render();
    resume.mockRejectedValueOnce(new ApiError(409, "resumed moments ago", "session_running"));
    button("Resume here").click();
    await vi.waitFor(() => expect(text()).toContain("Looking for its terminal"));
    // The live index then finds it in a built-in terminal.
    liveSessions.sessions = [
      live({ app: "builtin", app_name: "Built-in terminal", id: "t9", tty: "/dev/ttys011" }),
    ];
    flushSync();
    expect(sockets.map((s) => s.id)).toEqual(["t9"]);
  });

  it("does not offer Resume here for sessions other than Claude's", async () => {
    sessionTerminal.show(sessionId, "t1");
    sessionTerminal.markEnded("t1");
    render("codex");
    expect(text()).toContain("Only Claude Code sessions on this machine can be resumed here.");
    expect(() => button("Resume here")).toThrow();
  });
});
