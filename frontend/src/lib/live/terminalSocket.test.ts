import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import type { LiveptyInfo } from "../api/generated/index";
import { ApiError } from "../api/runtime.js";
import {
  connectTerminal,
  TERMINAL_MAX_FAILED_ATTEMPTS,
  TERMINAL_RETRY_BASE_MS,
  terminalSocketUrl,
  type TerminalWebSocket,
} from "./terminalSocket.js";

class FakeSocket implements TerminalWebSocket {
  binaryType: BinaryType = "blob";
  readyState = 0;
  onopen: ((event: Event) => void) | null = null;
  onmessage: ((event: MessageEvent) => void) | null = null;
  onclose: ((event: CloseEvent) => void) | null = null;
  onerror: ((event: Event) => void) | null = null;
  sent: unknown[] = [];
  closedWith: number | undefined;

  constructor(readonly url: string) {}

  send(data: string) {
    this.sent.push(JSON.parse(data));
  }
  close(code?: number) {
    this.closedWith = code;
  }

  // Server side.
  open() {
    this.readyState = 1;
  }
  text(message: object) {
    this.onmessage?.(new MessageEvent("message", { data: JSON.stringify(message) }));
  }
  binary(text: string) {
    const bytes = new TextEncoder().encode(text);
    this.onmessage?.(new MessageEvent("message", { data: bytes.buffer }));
  }
  drop(code: number) {
    this.readyState = 3;
    this.onclose?.(new CloseEvent("close", { code }));
  }
}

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

function setup(exists: (id: string) => Promise<boolean> = async () => true) {
  const sockets: FakeSocket[] = [];
  const output: string[] = [];
  const decoder = new TextDecoder();
  const onHello = vi.fn();
  const onExit = vi.fn();
  const onClosed = vi.fn();
  const onFailed = vi.fn();
  const existsSpy = vi.fn(exists);
  const conn = connectTerminal({
    id: "t1",
    createSocket: (url) => {
      const socket = new FakeSocket(url);
      sockets.push(socket);
      return socket;
    },
    url: (id, from) => `ws://test/${id}?from=${from}`,
    exists: existsSpy,
    onHello,
    onOutput: (data) => output.push(decoder.decode(data)),
    onExit,
    onClosed,
    onFailed,
  });
  const attach = (socket: FakeSocket, start: number, terminal = info) => {
    socket.open();
    socket.text({ type: "hello", terminal, start });
  };
  return { conn, sockets, output, onHello, onExit, onClosed, onFailed, existsSpy, attach };
}

beforeEach(() => {
  vi.useFakeTimers();
});

afterEach(() => {
  vi.useRealTimers();
});

describe("connectTerminal", () => {
  it("attaches from offset 0 and passes on the replay and live output", () => {
    const t = setup();
    expect(t.sockets[0]!.url).toBe("ws://test/t1?from=0");
    expect(t.sockets[0]!.binaryType).toBe("arraybuffer");
    t.attach(t.sockets[0]!, 0);
    t.sockets[0]!.binary("hello ");
    t.sockets[0]!.binary("world");
    expect(t.output).toEqual(["hello ", "world"]);
    expect(t.onHello).toHaveBeenCalledWith(info, true);
  });

  it("reattaches at once after close 4000 from the hello's start plus the bytes received", () => {
    const t = setup();
    // The ring kept output from offset 1000 on.
    t.attach(t.sockets[0]!, 1000);
    t.sockets[0]!.binary("ab");
    // Two characters, five bytes: the offset counts bytes.
    t.sockets[0]!.binary("é€");
    t.sockets[0]!.drop(4000);
    expect(t.sockets).toHaveLength(2);
    expect(t.sockets[1]!.url).toBe("ws://test/t1?from=1007");
    t.attach(t.sockets[1]!, 1007);
    t.sockets[1]!.binary("c");
    expect(t.output.join("")).toBe("abé€c");
    expect(t.onHello).toHaveBeenLastCalledWith(info, false);
    expect(t.existsSpy).not.toHaveBeenCalled();
  });

  it("drops the bytes a reattach repeats", () => {
    const t = setup();
    t.attach(t.sockets[0]!, 0);
    t.sockets[0]!.binary("abc");
    t.sockets[0]!.drop(4000);
    // A server that answers from an earlier offset than asked.
    t.attach(t.sockets[1]!, 1);
    t.sockets[1]!.binary("bcd");
    expect(t.output.join("")).toBe("abcd");
  });

  it("reconnects with a backoff after a dropped socket, from where it stood", async () => {
    const t = setup();
    t.attach(t.sockets[0]!, 0);
    t.sockets[0]!.binary("xy");
    t.sockets[0]!.drop(1006);
    await vi.advanceTimersByTimeAsync(TERMINAL_RETRY_BASE_MS - 1);
    expect(t.sockets).toHaveLength(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(t.sockets).toHaveLength(2);
    expect(t.sockets[1]!.url).toBe("ws://test/t1?from=2");
  });

  it("asks whether the terminal exists when a socket closes before its hello, and stops when it is gone", async () => {
    const t = setup(async () => false);
    t.sockets[0]!.drop(1006);
    await vi.runAllTimersAsync();
    expect(t.existsSpy).toHaveBeenCalledWith("t1");
    expect(t.onClosed).toHaveBeenCalledTimes(1);
    expect(t.sockets).toHaveLength(1);
  });

  it("keeps retrying a terminal that exists while the socket fails", async () => {
    const t = setup(async () => true);
    t.sockets[0]!.drop(1006);
    await vi.advanceTimersByTimeAsync(TERMINAL_RETRY_BASE_MS);
    expect(t.sockets).toHaveLength(2);
    t.sockets[1]!.drop(1006);
    // The second wait is twice as long.
    await vi.advanceTimersByTimeAsync(TERMINAL_RETRY_BASE_MS);
    expect(t.sockets).toHaveLength(2);
    await vi.advanceTimersByTimeAsync(TERMINAL_RETRY_BASE_MS);
    expect(t.sockets).toHaveLength(3);
    expect(t.onClosed).not.toHaveBeenCalled();
  });

  it("stops after attempts in a row that end before a hello, and tries again on retry", async () => {
    const t = setup(async () => true);
    // A hello in between starts the count again.
    t.sockets[0]!.drop(1006);
    await vi.runOnlyPendingTimersAsync();
    t.attach(t.sockets[1]!, 0);
    t.sockets[1]!.drop(1006);
    for (let i = 0; i < TERMINAL_MAX_FAILED_ATTEMPTS; i++) {
      await vi.runOnlyPendingTimersAsync();
      expect(t.onFailed).not.toHaveBeenCalled();
      t.sockets.at(-1)!.drop(1006);
    }
    await vi.runAllTimersAsync();
    expect(t.onFailed).toHaveBeenCalledExactlyOnceWith("unreachable");
    expect(t.onClosed).not.toHaveBeenCalled();
    const attempts = t.sockets.length;
    expect(attempts).toBe(2 + TERMINAL_MAX_FAILED_ATTEMPTS);

    t.conn.retry();
    expect(t.sockets).toHaveLength(attempts + 1);
    t.attach(t.sockets.at(-1)!, 0);
    expect(t.onHello).toHaveBeenCalledTimes(2);
  });

  it("stops at once when the server refuses the app's credentials", async () => {
    const t = setup(async () => {
      throw new ApiError(401, "unauthorized");
    });
    t.sockets[0]!.drop(1006);
    await vi.runAllTimersAsync();
    expect(t.onFailed).toHaveBeenCalledExactlyOnceWith("unauthorized");
    expect(t.sockets).toHaveLength(1);
  });

  it("counts a socket that cannot be created as a failed attempt instead of stalling", async () => {
    const onFailed = vi.fn();
    const createSocket = vi.fn(() => {
      throw new SyntaxError("bad URL");
    });
    connectTerminal({
      id: "t1",
      createSocket,
      url: (id, from) => `ws://test/${id}?from=${from}`,
      exists: async () => true,
      onOutput() {},
      onExit() {},
      onClosed() {},
      onFailed,
    });
    await vi.runAllTimersAsync();
    expect(createSocket).toHaveBeenCalledTimes(TERMINAL_MAX_FAILED_ATTEMPTS);
    expect(onFailed).toHaveBeenCalledExactlyOnceWith("unreachable");
  });

  it("reports the exit and keeps the socket; closed ends the connection", async () => {
    const t = setup();
    t.attach(t.sockets[0]!, 0);
    t.sockets[0]!.text({ type: "exit", exit_code: -1 });
    expect(t.onExit).toHaveBeenCalledWith(-1);
    expect(t.onClosed).not.toHaveBeenCalled();
    t.sockets[0]!.text({ type: "closed" });
    t.sockets[0]!.drop(1000);
    await vi.runAllTimersAsync();
    expect(t.onClosed).toHaveBeenCalledTimes(1);
    expect(t.sockets).toHaveLength(1);
  });

  it("reports an exit that happened while away only after the output that preceded it", () => {
    // One ordered log of output and exit.
    const events: string[] = [];
    const onDetached = vi.fn();
    const sockets: FakeSocket[] = [];
    connectTerminal({
      id: "t1",
      createSocket: (url) => {
        const socket = new FakeSocket(url);
        sockets.push(socket);
        return socket;
      },
      url: (id, from) => `ws://test/${id}?from=${from}`,
      exists: async () => true,
      onOutput: (data) => events.push(new TextDecoder().decode(data)),
      onExit: (code) => events.push(`exit ${code}`),
      onClosed: vi.fn(),
      onDetached,
    });
    sockets[0]!.open();
    sockets[0]!.text({ type: "hello", terminal: info, start: 0 });
    sockets[0]!.binary("ab");
    sockets[0]!.drop(4000);
    expect(onDetached).toHaveBeenCalledTimes(1);
    sockets[1]!.open();
    sockets[1]!.text({
      type: "hello",
      terminal: { ...info, exited: true, exit_code: 3, end: 5 },
      start: 2,
    });
    expect(events).toEqual(["ab"]);
    sockets[1]!.binary("cde");
    expect(events).toEqual(["ab", "cde", "exit 3"]);
  });

  it("reports an exit once, also when a later attach finds the terminal exited", () => {
    const t = setup();
    t.attach(t.sockets[0]!, 0);
    t.sockets[0]!.text({ type: "exit", exit_code: 0 });
    t.sockets[0]!.drop(4000);
    t.attach(t.sockets[1]!, 0, { ...info, exited: true, exit_code: 0, end: 0 });
    expect(t.onExit).toHaveBeenCalledExactlyOnceWith(0);
  });

  it("sends input and the size once attached, and the size again after a reattach", () => {
    const t = setup();
    t.conn.input("lost");
    t.conn.resize(80, 24);
    t.attach(t.sockets[0]!, 0);
    t.conn.input("hi\r");
    expect(t.sockets[0]!.sent).toEqual([
      { type: "resize", cols: 80, rows: 24 },
      { type: "input", data: "hi\r" },
    ]);
    t.conn.resize(120, 40);
    t.sockets[0]!.drop(4000);
    t.attach(t.sockets[1]!, 0);
    expect(t.sockets[1]!.sent).toEqual([{ type: "resize", cols: 120, rows: 40 }]);
  });

  it("closes the socket on dispose and neither reconnects nor reports a close", async () => {
    const t = setup();
    t.attach(t.sockets[0]!, 0);
    t.conn.dispose();
    expect(t.sockets[0]!.closedWith).toBe(1000);
    t.sockets[0]!.drop(1006);
    await vi.runAllTimersAsync();
    expect(t.sockets).toHaveLength(1);
    expect(t.onClosed).not.toHaveBeenCalled();
  });

  it("cancels a pending reconnect on dispose", async () => {
    const t = setup();
    t.attach(t.sockets[0]!, 0);
    t.sockets[0]!.drop(1006);
    t.conn.dispose();
    await vi.runAllTimersAsync();
    expect(t.sockets).toHaveLength(1);
  });
});

describe("terminalSocketUrl", () => {
  afterEach(() => {
    localStorage.clear();
  });

  it("uses the page's host over ws with the offset", () => {
    const url = new URL(terminalSocketUrl("a b", 42));
    expect(url.protocol).toBe("ws:");
    expect(url.host).toBe(window.location.host);
    expect(url.pathname).toBe("/api/v1/live/terminals/a%20b/socket");
    expect(url.searchParams.get("from")).toBe("42");
    expect(url.searchParams.has("token")).toBe(false);
  });

  it("targets the selected server and carries its token", () => {
    localStorage.setItem("agentsview-server-url", "https://remote.example:9000");
    localStorage.setItem("agentsview-auth-token::https://remote.example:9000", "s3cret");
    const url = new URL(terminalSocketUrl("t1", 0));
    expect(url.protocol).toBe("wss:");
    expect(url.host).toBe("remote.example:9000");
    expect(url.searchParams.get("token")).toBe("s3cret");
  });
});
