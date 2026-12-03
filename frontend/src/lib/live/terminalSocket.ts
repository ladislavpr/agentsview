import { LiveService, type LiveptyInfo } from "../api/generated/index";
import { getAuthToken, getGeneratedBase } from "../api/runtime.js";
import { createTerminalFeed } from "./terminalFeed.js";

/** First reconnect delay after a dropped socket; it doubles up to
 * TERMINAL_RETRY_MAX_MS. */
export const TERMINAL_RETRY_BASE_MS = 500;
export const TERMINAL_RETRY_MAX_MS = 10_000;
/** The server closes a socket whose client fell behind the output with
 * this status; the client attaches again from the offset it reached. */
export const TERMINAL_CLOSE_BEHIND = 4000;

/** What the client needs of a WebSocket, so tests can hand in a fake. */
export interface TerminalWebSocket {
  binaryType: BinaryType;
  readonly readyState: number;
  onopen: ((event: Event) => void) | null;
  onmessage: ((event: MessageEvent) => void) | null;
  onclose: ((event: CloseEvent) => void) | null;
  onerror: ((event: Event) => void) | null;
  send(data: string): void;
  close(code?: number, reason?: string): void;
}

export interface TerminalSocketHandlers {
  /** The terminal as the server describes it, on every (re)attach.
   * `first` is true for the first attach of this connection. */
  onHello?(info: LiveptyInfo, first: boolean): void;
  /** New output bytes, each passed on once, in order. */
  onOutput(data: Uint8Array): void;
  /** The command exited; -1 when a signal ended it. Reported after the
   * output that came before the exit, also when it exited while the
   * socket was away (a reattach finds it exited). */
  onExit(exitCode: number): void;
  /** An attached socket dropped; the client attaches again. */
  onDetached?(): void;
  /** The server closed or forgot the terminal, or it does not exist. The
   * connection is over. */
  onClosed(): void;
}

export interface TerminalSocketOptions extends TerminalSocketHandlers {
  id: string;
  /** Opens a socket; a browser WebSocket by default. */
  createSocket?: (url: string) => TerminalWebSocket;
  /** The socket URL for attaching from a byte offset. */
  url?: (id: string, from: number) => string;
  /** Whether the server still has the terminal, asked when a socket
   * closes before it attached (the handshake failed, perhaps with 404). */
  exists?: (id: string) => Promise<boolean>;
}

export interface TerminalConnection {
  /** Types `data` into the terminal (dropped while detached). */
  input(data: string): void;
  /** Sets the terminal's size; sent again after each reattach. */
  resize(cols: number, rows: number): void;
  /** Closes the connection for good. */
  dispose(): void;
}

/** The terminal socket's URL, with the auth token as a query parameter
 * when the app has one: a browser cannot set headers on a WebSocket. */
export function terminalSocketUrl(id: string, from: number): string {
  const path = `/api/v1/live/terminals/${encodeURIComponent(id)}/socket`;
  const url = new URL(`${getGeneratedBase()}${path}`, window.location.origin);
  url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
  url.searchParams.set("from", String(from));
  const token = getAuthToken();
  if (token) url.searchParams.set("token", token);
  return url.toString();
}

async function terminalExists(id: string): Promise<boolean> {
  const { terminals } = await LiveService.getApiV1LiveTerminals();
  return terminals.some((t) => t.id === id);
}

interface ServerMessage {
  type?: unknown;
  terminal?: LiveptyInfo;
  start?: unknown;
  exit_code?: unknown;
}

/**
 * Attaches to a built-in terminal over its WebSocket
 * (`GET /api/v1/live/terminals/{id}/socket?from=N`) and keeps attached:
 *
 * - The server sends a hello with the offset of the first byte that
 *   follows, then the output as binary frames. The client counts bytes
 *   from that offset, so it always knows where it stands.
 * - A socket closed with 4000 (fell behind) reattaches at once from the
 *   offset reached; any other drop reattaches from there after a backoff.
 *   Output is passed on once across reattaches.
 * - A socket that closes before its hello may mean the terminal is gone:
 *   the client asks the server's list and stops when it is not there.
 * - `exit` reports the exit and keeps the socket (the terminal stays
 *   readable); `closed` ends the connection.
 */
export function connectTerminal(options: TerminalSocketOptions): TerminalConnection {
  const createSocket = options.createSocket ?? ((url) => new WebSocket(url));
  const urlFor = options.url ?? terminalSocketUrl;
  const exists = options.exists ?? terminalExists;
  const feed = createTerminalFeed();

  let socket: TerminalWebSocket | null = null;
  let attached = false;
  let first = true;
  let finished = false;
  /** The offset of the next binary frame's first byte. */
  let next = 0;
  let attempt = 0;
  let timer: ReturnType<typeof setTimeout> | null = null;
  let size: { cols: number; rows: number } | null = null;
  /** An exit the hello reported, held until the output up to the
   * terminal's end (the replay) has been passed on. */
  let pendingExit: { at: number; code: number } | null = null;
  let exitReported = false;

  function reportExit(code: number) {
    pendingExit = null;
    if (exitReported) return;
    exitReported = true;
    options.onExit(code);
  }

  function flushExit() {
    if (pendingExit && next >= pendingExit.at) reportExit(pendingExit.code);
  }

  function send(message: object) {
    if (socket && attached && socket.readyState === 1) socket.send(JSON.stringify(message));
  }

  function finish() {
    if (finished) return;
    finished = true;
    options.onClosed();
  }

  function connect() {
    timer = null;
    if (finished) return;
    attached = false;
    const ws = createSocket(urlFor(options.id, feed.end));
    ws.binaryType = "arraybuffer";
    socket = ws;
    ws.onmessage = (event) => {
      if (ws !== socket || finished) return;
      if (typeof event.data === "string") onText(event.data);
      // binaryType "arraybuffer": every binary frame is an ArrayBuffer.
      else onBinary(new Uint8Array(event.data as ArrayBuffer));
    };
    ws.onclose = (event) => {
      if (ws !== socket) return;
      socket = null;
      if (finished) return;
      if (attached) options.onDetached?.();
      void onDrop(event.code, attached);
    };
  }

  function onText(text: string) {
    let message: ServerMessage;
    try {
      message = JSON.parse(text) as ServerMessage;
    } catch {
      return;
    }
    switch (message.type) {
      case "hello": {
        attached = true;
        attempt = 0;
        next = typeof message.start === "number" ? message.start : feed.end;
        if (size) send({ type: "resize", ...size });
        const wasFirst = first;
        first = false;
        const terminal = message.terminal;
        if (terminal) options.onHello?.(terminal, wasFirst);
        if (terminal?.exited) {
          pendingExit = { at: terminal.end, code: terminal.exit_code };
          flushExit();
        }
        break;
      }
      case "exit":
        reportExit(typeof message.exit_code === "number" ? message.exit_code : -1);
        break;
      case "closed":
        finish();
        socket?.close(1000);
        break;
    }
  }

  function onBinary(data: Uint8Array) {
    if (!attached) return;
    const start = next;
    next += data.length;
    const fresh = feed.take(start, data);
    if (fresh) options.onOutput(fresh);
    flushExit();
  }

  async function onDrop(code: number, wasAttached: boolean) {
    if (code === TERMINAL_CLOSE_BEHIND) {
      connect();
      return;
    }
    if (!wasAttached) {
      let found = true;
      try {
        found = await exists(options.id);
      } catch {
        // The server is unreachable: keep trying.
      }
      if (finished) return;
      if (!found) {
        finish();
        return;
      }
    }
    const delay = Math.min(TERMINAL_RETRY_BASE_MS * 2 ** attempt, TERMINAL_RETRY_MAX_MS);
    attempt++;
    timer = setTimeout(connect, delay);
  }

  connect();

  return {
    input(data) {
      send({ type: "input", data });
    },
    resize(cols, rows) {
      if (cols <= 0 || rows <= 0) return;
      size = { cols, rows };
      send({ type: "resize", cols, rows });
    },
    dispose() {
      if (finished && socket === null) return;
      finished = true;
      if (timer !== null) clearTimeout(timer);
      timer = null;
      const ws = socket;
      socket = null;
      ws?.close(1000);
    },
  };
}
