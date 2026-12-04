// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { flushSync, mount, unmount } from "svelte";
import type { LiveptyInfo } from "../../api/generated/index";
import type { TerminalSocketOptions } from "../../live/terminalSocket.js";
import TerminalPane from "./TerminalPane.svelte";

type KeyHandler = (event: KeyboardEvent) => boolean;

/** xterm.js draws on a canvas jsdom lacks: a stand-in that records what
 * the pane does with it. */
const xterm = vi.hoisted(() => {
  class FakeTerminal {
    options: Record<string, unknown>;
    cols = 80;
    rows = 24;
    written: (string | Uint8Array)[] = [];
    addons: unknown[] = [];
    keyHandler: ((event: KeyboardEvent) => boolean) | null = null;
    dataListener: ((data: string) => void) | null = null;
    resizeListener: ((size: { cols: number; rows: number }) => void) | null = null;
    focused = 0;
    disposed = false;
    constructor(options: Record<string, unknown>) {
      this.options = { ...options };
      state.terms.push(this);
    }
    loadAddon(addon: unknown) {
      this.addons.push(addon);
    }
    open() {}
    write(data: string | Uint8Array) {
      this.written.push(data);
    }
    focus() {
      this.focused++;
    }
    attachCustomKeyEventHandler(handler: (event: KeyboardEvent) => boolean) {
      this.keyHandler = handler;
    }
    onData(listener: (data: string) => void) {
      this.dataListener = listener;
      return { dispose() {} };
    }
    onResize(listener: (size: { cols: number; rows: number }) => void) {
      this.resizeListener = listener;
      return { dispose() {} };
    }
    dispose() {
      this.disposed = true;
    }
  }
  class FakeWebgl {
    lost: (() => void) | null = null;
    disposed = false;
    constructor() {
      if (state.webglFails) throw new Error("no WebGL");
      state.webgl.push(this);
    }
    onContextLoss(listener: () => void) {
      this.lost = listener;
    }
    dispose() {
      this.disposed = true;
    }
  }
  const state = {
    terms: [] as FakeTerminal[],
    webgl: [] as FakeWebgl[],
    webglFails: false,
    FakeTerminal,
    FakeWebgl,
  };
  return state;
});

const sockets = vi.hoisted(() => ({
  opened: [] as {
    options: TerminalSocketOptions;
    input: ReturnType<typeof vi.fn>;
    resize: ReturnType<typeof vi.fn>;
    dispose: ReturnType<typeof vi.fn>;
    retry: ReturnType<typeof vi.fn>;
  }[],
}));

vi.mock("@xterm/xterm", () => ({ Terminal: xterm.FakeTerminal }));
vi.mock("@xterm/addon-fit", () => ({
  FitAddon: class {
    fit() {}
  },
}));
vi.mock("@xterm/addon-webgl", () => ({ WebglAddon: xterm.FakeWebgl }));
vi.mock("../../live/terminalSocket.js", () => ({
  connectTerminal: (options: TerminalSocketOptions) => {
    const conn = { options, input: vi.fn(), resize: vi.fn(), dispose: vi.fn(), retry: vi.fn() };
    sockets.opened.push(conn);
    return conn;
  },
}));

const info: LiveptyInfo = {
  id: "t1",
  pid: 10,
  tty: "/dev/ttys009",
  cwd: "/work",
  title: "claude",
  started_at: "2026-12-03T10:00:00Z",
  exited: false,
  exit_code: 0,
  end: 0,
};

let component: ReturnType<typeof mount> | undefined;
const onEnded = vi.fn();

function render(id = "t1") {
  const props = $state({ id, onEnded });
  component = mount(TerminalPane, { target: document.body, props });
  flushSync();
  return props;
}

const term = (i = 0) => xterm.terms[i]!;
const socket = (i = 0) => sockets.opened[i]!;
const text = (data: string | Uint8Array) =>
  typeof data === "string" ? data : new TextDecoder().decode(data);

beforeEach(() => {
  xterm.terms.length = 0;
  xterm.webgl.length = 0;
  xterm.webglFails = false;
  sockets.opened.length = 0;
  onEnded.mockReset();
});

afterEach(() => {
  if (component) unmount(component);
  component = undefined;
  vi.restoreAllMocks();
});

describe("TerminalPane", () => {
  it("attaches once and writes the terminal's output", () => {
    render();
    expect(sockets.opened).toHaveLength(1);
    expect(socket().options.id).toBe("t1");
    socket().options.onHello?.(info, true);
    socket().options.onOutput(new TextEncoder().encode("$ claude\r\n"));
    expect(term().written.map(text)).toEqual(["$ claude\r\n"]);
    expect(term().focused).toBe(1);
    flushSync();
    expect(document.body.querySelector("[role='status']")).toBeNull();
  });

  it("writes nothing for a terminal that had ended before it attached", () => {
    render();
    socket().options.onHello?.({ ...info, exited: true, exit_code: 0 }, true);
    socket().options.onOutput(new TextEncoder().encode("old output"));
    expect(term().written).toEqual([]);
    expect(term().options.disableStdin).toBe(true);
    expect(onEnded).toHaveBeenCalledExactlyOnceWith(false);
  });

  it("marks the end in the output when the command exits while shown", () => {
    render();
    socket().options.onHello?.(info, true);
    socket().options.onExit(2);
    socket().options.onClosed();
    expect(term().written.map(text)).toEqual([
      "\r\n\x1b[2m[The session ended with exit code 2]\x1b[0m\r\n",
    ]);
    expect(term().options.disableStdin).toBe(true);
    expect(onEnded).toHaveBeenCalledExactlyOnceWith(true);
  });

  it("sends Shift+Return as Esc+Return and leaves plain Return to xterm", () => {
    render();
    socket().options.onHello?.(info, true);
    const shiftEnter = new KeyboardEvent("keydown", {
      key: "Enter",
      shiftKey: true,
      cancelable: true,
    });
    expect((term().keyHandler as KeyHandler)(shiftEnter)).toBe(false);
    expect(shiftEnter.defaultPrevented).toBe(true);
    expect(socket().input).toHaveBeenCalledExactlyOnceWith("\x1b\r");
    // The keypress after it is swallowed too, so no plain Return follows.
    const keypress = new KeyboardEvent("keypress", { key: "Enter", shiftKey: true });
    expect((term().keyHandler as KeyHandler)(keypress)).toBe(false);
    expect(socket().input).toHaveBeenCalledTimes(1);
    expect((term().keyHandler as KeyHandler)(new KeyboardEvent("keydown", { key: "Enter" }))).toBe(
      true,
    );
  });

  it("passes typed data and size changes to the socket", () => {
    render();
    expect(socket().resize).toHaveBeenCalledWith(80, 24);
    term().dataListener?.("ls\r");
    term().resizeListener?.({ cols: 100, rows: 30 });
    expect(socket().input).toHaveBeenCalledWith("ls\r");
    expect(socket().resize).toHaveBeenLastCalledWith(100, 30);
  });

  it("draws with WebGL, dropping it when the GPU loses the context", () => {
    render();
    expect(term().addons).toContain(xterm.webgl[0]);
    xterm.webgl[0]!.lost?.();
    expect(xterm.webgl[0]!.disposed).toBe(true);
  });

  it("still shows the terminal without WebGL", () => {
    vi.spyOn(console, "warn").mockImplementation(() => {});
    xterm.webglFails = true;
    render();
    socket().options.onHello?.(info, true);
    socket().options.onOutput(new TextEncoder().encode("ok"));
    expect(term().written.map(text)).toEqual(["ok"]);
  });

  it("opens web links a program marks in a new tab, and nothing else", () => {
    const open = vi.spyOn(window, "open").mockImplementation(() => null);
    render();
    const handler = term().options.linkHandler as {
      activate: (event: MouseEvent, uri: string) => void;
    };
    handler.activate(new MouseEvent("click"), "javascript:alert(1)");
    handler.activate(new MouseEvent("click"), "file:///etc/passwd");
    expect(open).not.toHaveBeenCalled();
    handler.activate(new MouseEvent("click"), "https://example.com/pr/1");
    expect(open).toHaveBeenCalledExactlyOnceWith(
      "https://example.com/pr/1",
      "_blank",
      "noopener,noreferrer",
    );
  });

  it("shows that it reconnects while the socket is away", () => {
    render();
    expect(document.body.querySelector("[role='status']")?.textContent?.trim()).toBe(
      "Connecting to the terminal…",
    );
    socket().options.onHello?.(info, true);
    socket().options.onDetached?.();
    flushSync();
    expect(document.body.querySelector("[role='status']")?.textContent?.trim()).toBe(
      "Reconnecting to the terminal…",
    );
  });

  it("says why attaching stopped and tries again on Retry", () => {
    render();
    socket().options.onFailed?.("unauthorized");
    flushSync();
    const alert = document.body.querySelector("[role='alert']");
    expect(alert?.textContent).toContain("The server refused access to the terminal.");
    expect(document.body.querySelector("[role='status']")).toBeNull();

    alert!.querySelector("button")!.click();
    flushSync();
    expect(socket().retry).toHaveBeenCalledTimes(1);
    expect(sockets.opened).toHaveLength(1);
    expect(document.body.querySelector("[role='alert']")).toBeNull();
    expect(document.body.querySelector("[role='status']")?.textContent?.trim()).toBe(
      "Connecting to the terminal…",
    );

    socket().options.onFailed?.("unreachable");
    flushSync();
    expect(document.body.querySelector("[role='alert']")?.textContent).toContain(
      "Couldn't connect to the terminal.",
    );
  });

  it("closes the old connection before attaching to another terminal", () => {
    const props = render("t1");
    props.id = "t2";
    flushSync();
    expect(sockets.opened.map((s) => s.options.id)).toEqual(["t1", "t2"]);
    expect(socket(0).dispose).toHaveBeenCalledTimes(1);
    expect(term(0).disposed).toBe(true);
    expect(socket(1).dispose).not.toHaveBeenCalled();
    unmount(component!);
    component = undefined;
    expect(socket(1).dispose).toHaveBeenCalledTimes(1);
    expect(term(1).disposed).toBe(true);
  });
});
