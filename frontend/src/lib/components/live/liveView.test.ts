import { afterEach, describe, expect, it } from "vite-plus/test";
import type { LiveSession } from "../../api/generated/index";
import { setLocale } from "../../i18n/index.js";
import {
  branchLabel,
  countByStatus,
  groupLiveSessions,
  loadHideStale,
  loadViewMode,
  previewLine,
  saveHideStale,
  saveViewMode,
  stripMarkdown,
  terminalLabel,
  waitingFor,
} from "./liveView.js";

function session(id: string, cwd: string, overrides: Partial<LiveSession> = {}): LiveSession {
  return {
    id,
    pid: 1,
    cwd,
    project: cwd.split("/").pop()!,
    status: "idle",
    status_from_registry: false,
    preview: { assistant_is_newer: false, last_tools: [], message_count: 0 },
    pending_tool_use: false,
    stale: false,
    orphaned: false,
    terminal: { app: "iterm", app_name: "iTerm2" },
    ...overrides,
  };
}

describe("groupLiveSessions", () => {
  it("groups by working directory, largest group first, then by project name", () => {
    const groups = groupLiveSessions([
      session("1", "/w/zeta"),
      session("2", "/w/api"),
      session("3", "/w/web"),
      session("4", "/w/api"),
      session("5", "/w/beta"),
    ]);
    expect(groups.map((g) => [g.project, g.sessions.map((s) => s.id)])).toEqual([
      ["api", ["2", "4"]],
      ["beta", ["5"]],
      ["web", ["3"]],
      ["zeta", ["1"]],
    ]);
  });

  it("keeps same-named projects in different directories apart", () => {
    const groups = groupLiveSessions([session("1", "/a/app"), session("2", "/b/app")]);
    expect(groups.map((g) => g.key)).toEqual(["/a/app", "/b/app"]);
  });
});

describe("countByStatus", () => {
  it("counts every status, including ones with no sessions", () => {
    expect(
      countByStatus([
        session("1", "/w/a", { status: "working" }),
        session("2", "/w/a", { status: "waiting" }),
        session("3", "/w/b", { status: "working" }),
      ]),
    ).toEqual({ working: 2, waiting: 1, idle: 0, errored: 0, finished: 0 });
  });
});

describe("previewLine", () => {
  const base = { last_tools: [], message_count: 4 };

  it("shows the assistant text when it came after the user's message", () => {
    expect(
      previewLine({
        ...base,
        assistant_is_newer: true,
        last_user_message: "fix the test",
        last_assistant_text: "Done, the test passes.",
      }),
    ).toEqual({ role: "assistant", text: "Done, the test passes." });
  });

  it("shows the user's message when it is newer than the assistant text", () => {
    expect(
      previewLine({
        ...base,
        assistant_is_newer: false,
        last_user_message: "now update the docs",
        last_assistant_text: "Done, the test passes.",
      }),
    ).toEqual({ role: "user", text: "now update the docs" });
  });

  it("falls back to whichever text exists", () => {
    expect(
      previewLine({ ...base, assistant_is_newer: false, last_assistant_text: "Hello" }),
    ).toEqual({ role: "assistant", text: "Hello" });
    expect(previewLine({ ...base, assistant_is_newer: true, last_user_message: " hi " })).toEqual({
      role: "user",
      text: "hi",
    });
    expect(previewLine({ ...base, assistant_is_newer: false })).toBeNull();
  });

  it("shows Markdown as plain text", () => {
    expect(
      previewLine({ ...base, assistant_is_newer: true, last_assistant_text: "**Done.** See `x`" }),
    ).toEqual({ role: "assistant", text: "Done. See x" });
  });
});

describe("stripMarkdown", () => {
  it("drops heading, emphasis, strikethrough and code markers", () => {
    expect(stripMarkdown("## Summary\n**Fixed** the *login*, ~~not~~ `auth.ts`")).toBe(
      "Summary\nFixed the login, not auth.ts",
    );
    expect(stripMarkdown("__bold__ and _italic_")).toBe("bold and italic");
  });

  it("keeps the text of links and images and the code inside fences", () => {
    expect(stripMarkdown("Read [the docs](https://x.test/d) ![chart](c.png)")).toBe(
      "Read the docs chart",
    );
    expect(stripMarkdown("```ts\nconst a = 1;\n```")).toBe("const a = 1;");
    expect(stripMarkdown("> quoted line")).toBe("quoted line");
  });

  it("leaves markers inside words and lone asterisks alone", () => {
    expect(stripMarkdown("rename snake_case_name to 2 * 3")).toBe(
      "rename snake_case_name to 2 * 3",
    );
    expect(stripMarkdown("a*b*c")).toBe("a*b*c");
  });
});

describe("branchLabel", () => {
  it("names a real branch and hides the detached HEAD or a missing one", () => {
    expect(branchLabel("feat/cart")).toBe("feat/cart");
    expect(branchLabel("HEAD")).toBeNull();
    expect(branchLabel("")).toBeNull();
    expect(branchLabel(undefined)).toBeNull();
  });
});

describe("waitingFor", () => {
  it("tells an approval prompt from a question to the user", () => {
    expect(waitingFor(session("1", "/w", { status: "waiting", pending_tool_use: true }))).toBe(
      "approval",
    );
    expect(waitingFor(session("1", "/w", { status: "waiting" }))).toBe("reply");
    // A pending tool call of a working session is a tool still running.
    expect(waitingFor(session("1", "/w", { status: "working", pending_tool_use: true }))).toBe(
      null,
    );
  });

  it("tells a question asked with a tool from a tool to allow", () => {
    const pending = (...names: string[]) =>
      session("1", "/w", {
        status: "waiting",
        pending_tool_use: true,
        preview: {
          assistant_is_newer: true,
          last_tools: names.map((name) => ({ name, warnings: [] })),
          message_count: 1,
        },
      });
    expect(waitingFor(pending("AskUserQuestion"))).toBe("question");
    expect(waitingFor(pending("ExitPlanMode"))).toBe("question");
    expect(waitingFor(pending("Bash"))).toBe("approval");
    expect(waitingFor(pending("Read", "AskUserQuestion"))).toBe("question");
  });
});

describe("terminalLabel", () => {
  it("adds the tmux pane to the terminal app", () => {
    expect(
      terminalLabel(
        session("1", "/w", {
          terminal: {
            app: "iterm",
            app_name: "iTerm2",
            tmux: { session: "dev", window: 2, pane: 1 },
          },
        }),
      ),
    ).toBe("iTerm2 · tmux dev:2.1");
    expect(terminalLabel(session("1", "/w"))).toBe("iTerm2");
  });

  it("names the app's own terminals in the UI language, not by the server's name", () => {
    const builtin = session("1", "/w", {
      terminal: { app: "builtin", app_name: "server name", id: "t1", tty: "/dev/ttys010" },
    });
    expect(terminalLabel(builtin)).toBe("Built-in terminal");
    setLocale("fr");
    try {
      expect(terminalLabel(builtin)).toBe("Terminal intégré");
    } finally {
      setLocale("en");
    }
  });
});

describe("view preferences", () => {
  afterEach(() => localStorage.clear());

  it("remember the list view and the stale filter", () => {
    expect(loadViewMode()).toBe("grid");
    expect(loadHideStale()).toBe(false);
    saveViewMode("list");
    saveHideStale(true);
    expect(loadViewMode()).toBe("list");
    expect(loadHideStale()).toBe(true);
    saveHideStale(false);
    expect(loadHideStale()).toBe(false);
  });
});
