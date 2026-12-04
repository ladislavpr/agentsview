// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import type { LiveSession } from "../api/generated/index";
import { ApiError } from "../api/runtime.js";
import { liveSessions } from "./live.svelte.js";
import { liveControl } from "./liveControl.svelte.js";
import { router } from "./router.svelte.js";
import {
  RESUME_WAIT_MS,
  sessionTerminal,
  terminalViewState,
  type TerminalViewInput,
} from "./sessionTerminal.svelte.js";

const resume = vi.hoisted(() => vi.fn());
const focus = vi.hoisted(() => vi.fn());

vi.mock("../api/generated/index", () => ({
  SessionsService: { postApiV1SessionsByIdResume: resume },
  LiveService: { postApiV1LiveSessionsByIdFocus: focus },
}));

// The store keeps its state per session: a fresh id per test.
let SESSION = "";
let serial = 0;

function live(terminal: LiveSession["terminal"], id = SESSION): LiveSession {
  return {
    id,
    pid: 7001,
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

const builtin = (id: string | undefined) =>
  live({ app: "builtin", app_name: "Built-in terminal", id, tty: "/dev/ttys010" });
const iterm = () => live({ app: "iterm", app_name: "iTerm2", tty: "/dev/ttys001" });

function input(overrides: Partial<TerminalViewInput>): TerminalViewInput {
  return {
    live: undefined,
    opened: undefined,
    ended: () => false,
    kept: undefined,
    awaiting: false,
    ...overrides,
  };
}

describe("terminalViewState", () => {
  const other = live({ app: "iterm", app_name: "iTerm2", tty: "/dev/ttys001" }, "s");
  const endedT1 = (id: string) => id === "t1";
  it.each([
    [
      "a session in a built-in terminal",
      input({ live: builtin("t1") }),
      { kind: "terminal", id: "t1", ended: false },
    ],
    ["a session in another terminal", input({ live: other }), { kind: "elsewhere", live: other }],
    ["a session that does not run", input({}), { kind: "not-running" }],
    [
      "a terminal opened here before the live index sees it",
      input({ opened: "t2" }),
      { kind: "terminal", id: "t2", ended: false },
    ],
    ["an opened terminal that ended", input({ opened: "t1", ended: endedT1 }), { kind: "ended" }],
    [
      "an opened terminal that ended while it showed",
      input({ opened: "t1", ended: endedT1, kept: "t1" }),
      { kind: "terminal", id: "t1", ended: true },
    ],
    [
      "a terminal that ended while it showed, after the live index dropped the session",
      input({ ended: endedT1, kept: "t1" }),
      { kind: "terminal", id: "t1", ended: true },
    ],
    [
      "a kept terminal while the live index names another one that ended",
      input({ live: builtin("t3"), ended: () => true, kept: "t1" }),
      { kind: "ended" },
    ],
    [
      "a new terminal while the live index still names the ended one",
      input({ live: builtin("t1"), opened: "t2", ended: endedT1 }),
      { kind: "terminal", id: "t2", ended: false },
    ],
    [
      "a session now in another terminal after its built-in one ended",
      input({ live: other, opened: "t1", ended: endedT1, kept: "t1" }),
      { kind: "elsewhere", live: other },
    ],
    [
      "a built-in session whose terminal is not named yet",
      input({ live: builtin(undefined) }),
      { kind: "looking" },
    ],
    [
      "a session the server says runs, not found yet",
      input({ awaiting: true }),
      { kind: "looking" },
    ],
    [
      "a session found running by a resume from its ended terminal",
      input({ opened: "t1", ended: endedT1, kept: "t1", awaiting: true }),
      { kind: "looking" },
    ],
  ])("%s", (_name, given, want) => {
    expect(terminalViewState(given)).toEqual(want);
  });
});

beforeEach(() => {
  serial++;
  SESSION = `5f0c1d2e-0000-4000-8000-${String(serial).padStart(12, "0")}`;
  liveSessions.sessions = [];
  resume.mockReset();
  focus.mockReset();
  router.navigate("live");
});

afterEach(() => {
  vi.useRealTimers();
});

describe("Resume here", () => {
  it("resumes with the builtin opener and shows the new terminal", async () => {
    resume.mockResolvedValue({ launched: true, terminal_id: "t7", command: "claude --resume x" });
    expect(sessionTerminal.offersTerminal(SESSION)).toBe(false);
    await expect(sessionTerminal.resumeHere(SESSION)).resolves.toBeNull();
    expect(resume).toHaveBeenCalledExactlyOnceWith({ id: SESSION }, { opener_id: "builtin" });
    expect(sessionTerminal.offersTerminal(SESSION)).toBe(true);
    expect(sessionTerminal.view(SESSION)).toBe("terminal");
    expect(sessionTerminal.state(SESSION)).toEqual({ kind: "terminal", id: "t7", ended: false });
  });

  it("shows the running session's terminal when the server answers session_running", async () => {
    liveSessions.sessions = [builtin("t3")];
    resume.mockRejectedValue(new ApiError(409, "session is running", "session_running"));
    await expect(sessionTerminal.resumeHere(SESSION)).resolves.toBeNull();
    expect(sessionTerminal.view(SESSION)).toBe("terminal");
    expect(sessionTerminal.state(SESSION)).toEqual({ kind: "terminal", id: "t3", ended: false });
    expect(sessionTerminal.error(SESSION)).toBeNull();
  });

  it("says where it runs when the running session is in another terminal", async () => {
    const elsewhere = iterm();
    liveSessions.sessions = [elsewhere];
    resume.mockRejectedValue(new ApiError(409, "session is running", "session_running"));
    await sessionTerminal.resumeHere(SESSION);
    expect(sessionTerminal.view(SESSION)).toBe("terminal");
    expect(sessionTerminal.state(SESSION)).toEqual({ kind: "elsewhere", live: elsewhere });
  });

  it("looks for a session resumed moments ago, then gives up", async () => {
    vi.useFakeTimers();
    resume.mockRejectedValue(new ApiError(409, "resumed moments ago", "session_running"));
    await sessionTerminal.resumeHere(SESSION);
    expect(sessionTerminal.state(SESSION)).toEqual({ kind: "looking" });
    expect(sessionTerminal.offersTerminal(SESSION)).toBe(true);
    vi.advanceTimersByTime(RESUME_WAIT_MS);
    expect(sessionTerminal.offersTerminal(SESSION)).toBe(false);
    expect(sessionTerminal.state(SESSION)).toEqual({ kind: "not-running" });
  });

  it("reports a folder conflict without switching views", async () => {
    resume.mockRejectedValue(new ApiError(409, "the session's folder is gone"));
    const failure = await sessionTerminal.resumeHere(SESSION);
    expect(failure).toBe("Couldn't resume here: the session's folder is gone");
    expect(sessionTerminal.error(SESSION)).toBe(failure);
    expect(sessionTerminal.view(SESSION)).toBe("transcript");
    expect(sessionTerminal.offersTerminal(SESSION)).toBe(false);
  });

  it.each([501, 503])("says built-in terminals are unavailable on %i", async (status) => {
    resume.mockRejectedValue(new ApiError(status, "nope"));
    await expect(sessionTerminal.resumeHere(SESSION)).resolves.toBe(
      "This server can't run built-in terminals.",
    );
  });

  it("treats an answer without a terminal as a failure", async () => {
    resume.mockResolvedValue({ launched: false, command: "claude --resume x", error: "no pty" });
    await expect(sessionTerminal.resumeHere(SESSION)).resolves.toBe("Couldn't resume here: no pty");
    expect(sessionTerminal.view(SESSION)).toBe("transcript");
  });

  it("keeps each session's resume pending until its own answer lands", async () => {
    const other = `${SESSION}-b`;
    const answers: Array<(value: unknown) => void> = [];
    resume.mockImplementation(() => new Promise((resolve) => answers.push(resolve)));
    const first = sessionTerminal.resumeHere(SESSION);
    const second = sessionTerminal.resumeHere(other);
    expect(sessionTerminal.resuming(SESSION)).toBe(true);
    expect(sessionTerminal.resuming(other)).toBe(true);

    answers[0]!({ launched: true, terminal_id: "t1", command: "" });
    await first;
    expect(sessionTerminal.resuming(SESSION)).toBe(false);
    expect(sessionTerminal.resuming(other)).toBe(true);
    // A second click on the other session while it runs sends nothing.
    await expect(sessionTerminal.resumeHere(other)).resolves.toBeNull();
    expect(resume).toHaveBeenCalledTimes(2);

    answers[1]!({ launched: true, terminal_id: "t2", command: "" });
    await second;
    expect(sessionTerminal.resuming(other)).toBe(false);
  });

  it("clears the last failure when a later resume works", async () => {
    resume.mockRejectedValueOnce(new ApiError(500, "boom"));
    await sessionTerminal.resumeHere(SESSION);
    resume.mockResolvedValueOnce({ launched: true, terminal_id: "t8", command: "" });
    await sessionTerminal.resumeHere(SESSION);
    expect(sessionTerminal.error(SESSION)).toBeNull();
  });
});

describe("Focus on a session in a built-in terminal", () => {
  it("opens the session page on its terminal", async () => {
    focus.mockResolvedValue({ builtin_terminal: "t4" });
    await expect(liveControl.run(SESSION, "focus")).resolves.toBe(true);
    expect(router.route).toBe("sessions");
    expect(router.sessionId).toBe(SESSION);
    expect(window.location.pathname).toBe(`/sessions/${SESSION}`);
    expect(sessionTerminal.view(SESSION)).toBe("terminal");
    expect(sessionTerminal.state(SESSION)).toEqual({ kind: "terminal", id: "t4", ended: false });
  });

  it("stays where it is when the server raised a window", async () => {
    focus.mockResolvedValue({});
    await liveControl.run(SESSION, "focus");
    expect(router.route).toBe("live");
    expect(sessionTerminal.offersTerminal(SESSION)).toBe(false);
  });
});
