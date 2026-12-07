import { describe, expect, it } from "vite-plus/test";
import type { LiveSession } from "../../api/generated/index";
import {
  matchesLiveFilter,
  projectOptions,
  terminalOptions,
  toggled,
  type LiveFilter,
} from "./liveFilter.js";

function live(id: string, overrides: Partial<LiveSession> = {}): LiveSession {
  return {
    id,
    pid: 1,
    cwd: "/w/api",
    project: "api",
    status: "working",
    status_from_registry: false,
    title: `Task ${id}`,
    preview: { assistant_is_newer: false, last_tools: [], message_count: 1 },
    pending_tool_use: false,
    stale: false,
    orphaned: false,
    terminal: { app: "iterm", app_name: "iTerm2" },
    ...overrides,
  };
}

const builtin = { app: "builtin", app_name: "Built-in terminal", id: "T1" };

const none: LiveFilter = {
  terminals: new Set(),
  statuses: new Set(),
  projects: new Set(),
  query: "",
};

describe("terminalOptions", () => {
  it("offers each terminal the sessions run in, by name, with its count", () => {
    const sessions = [live("a"), live("b", { terminal: builtin }), live("c")];
    expect(terminalOptions(sessions, new Set())).toEqual([
      { value: "builtin", label: "Built-in terminal", count: 1 },
      { value: "iterm", label: "iTerm2", count: 2 },
    ]);
  });

  it("keeps a chosen terminal no session runs in any more, under its name, so it can be cleared", () => {
    expect(terminalOptions([live("a")], new Set(["builtin", "ghostty"]))).toEqual([
      { value: "builtin", label: "Built-in terminal", count: 0 },
      // A terminal the app can't open sessions in keeps its ID.
      { value: "ghostty", label: "ghostty", count: 0 },
      { value: "iterm", label: "iTerm2", count: 1 },
    ]);
  });
});

describe("projectOptions", () => {
  it("offers each folder under the name its group heading shows", () => {
    const sessions = [
      live("a"),
      live("b", { cwd: "/w/web", project: "web" }),
      live("c", { cwd: "/w/api" }),
      live("d", { cwd: "/w/tools", project: "" }),
    ];
    const options = projectOptions(sessions, new Set(["/w/gone"]));
    expect(options.find((o) => o.value === "/w/api")).toEqual({
      value: "/w/api",
      label: "api",
      count: 2,
    });
    expect(options.find((o) => o.value === "/w/web")?.label).toBe("web");
    // No project name: the folder, as the heading shows it.
    expect(options.find((o) => o.value === "/w/tools")?.label).toBe("/w/tools");
    // A chosen folder no session runs in any more stays, under its path.
    expect(options.find((o) => o.value === "/w/gone")).toEqual({
      value: "/w/gone",
      label: "/w/gone",
      count: 0,
    });
  });
});

describe("matchesLiveFilter", () => {
  it("shows every session with nothing chosen", () => {
    expect(matchesLiveFilter(live("a"), none, "Task a")).toBe(true);
  });

  it("matches any chosen value within a part and every part that is set", () => {
    const filter: LiveFilter = {
      ...none,
      terminals: new Set(["builtin", "iterm"]),
      statuses: new Set(["waiting"]),
    };
    expect(matchesLiveFilter(live("a", { status: "waiting" }), filter, "")).toBe(true);
    expect(matchesLiveFilter(live("b", { status: "working" }), filter, "")).toBe(false);
    expect(
      matchesLiveFilter(
        live("c", { status: "waiting", terminal: { app: "ghostty", app_name: "Ghostty" } }),
        filter,
        "",
      ),
    ).toBe(false);
  });

  it("filters by the folder a session runs in", () => {
    const filter = { ...none, projects: new Set(["/w/web"]) };
    expect(matchesLiveFilter(live("a", { cwd: "/w/web" }), filter, "")).toBe(true);
    expect(matchesLiveFilter(live("b"), filter, "")).toBe(false);
  });

  it("matches the query against the shown title, project, branch and folder, ignoring case", () => {
    const session = live("a", { branch: "feat/cart", cwd: "/w/shop-1", project: "shop" });
    const matches = (query: string) =>
      matchesLiveFilter(session, { ...none, query }, "Checkout flow");
    expect(matches("checkout")).toBe(true);
    expect(matches("  SHOP ")).toBe(true);
    expect(matches("cart")).toBe(true);
    expect(matches("shop-1")).toBe(true);
    // The session's own title is replaced by the shown one.
    expect(matches("Task a")).toBe(false);
  });
});

describe("toggled", () => {
  it("adds a missing value and removes a present one, leaving the set as it was", () => {
    const set = new Set(["a"]);
    expect([...toggled(set, "b")]).toEqual(["a", "b"]);
    expect([...toggled(set, "a")]).toEqual([]);
    expect([...set]).toEqual(["a"]);
  });
});
