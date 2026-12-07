import { describe, expect, it } from "vite-plus/test";
import { liveSession, prStatus, sessionPr, work } from "../../test-support/liveWork.js";
import {
  canTakePrompt,
  changesTip,
  cleanupRisk,
  fixText,
  hiddenPrsLabel,
  looseChanges,
  nextActionBody,
  prBadgeState,
  prTip,
  prTone,
  prsToFix,
  splitPrs,
  workPlace,
} from "./liveWork.js";

describe("canTakePrompt", () => {
  it("takes a prompt only from a running session idle at its input", () => {
    expect(canTakePrompt({ pid: 10, status: "idle" })).toBe(true);
    expect(canTakePrompt({ pid: 10, status: "working" })).toBe(false);
    expect(canTakePrompt({ pid: 10, status: "waiting" })).toBe(false);
    expect(canTakePrompt({ pid: 0, status: "idle" })).toBe(false);
  });
});

describe("workPlace", () => {
  it("names a linked worktree after its main checkout", () => {
    const place = workPlace(
      liveSession({
        work: work({
          root: "/work/shop-feat-cart",
          main_worktree: "/work/shop",
          branch: "feat/cart",
        }),
      }),
    );
    expect(place).toEqual({
      repo: "shop",
      path: "/work/shop-feat-cart",
      branch: "feat/cart",
      worktreeOf: "/work/shop",
    });
  });

  it("drops a detached HEAD and is null before the work was read", () => {
    expect(workPlace(liveSession({ work: work({ branch: "HEAD" }) }))!.branch).toBeNull();
    expect(workPlace(liveSession({ work: undefined }))).toBeNull();
  });
});

describe("looseChanges", () => {
  it("keeps only changes in repos the card shows no chip for", () => {
    const own = {
      path: "/work/shop",
      name: "shop",
      own_files: ["a.ts"],
      other_files: 0,
      other_paths: [],
    };
    const other = {
      path: "/work/lib",
      name: "lib",
      own_files: ["b.ts"],
      other_files: 0,
      other_paths: [],
    };
    const loose = {
      path: "/work/docs",
      name: "docs",
      own_files: ["c.md"],
      other_files: 0,
      other_paths: [],
    };
    const s = liveSession({
      work: work({ changes: [own, other, loose], repos: [{ path: "/work/lib", name: "lib" }] }),
    });
    expect(looseChanges(s)).toEqual([loose]);
  });
});

describe("cleanupRisk", () => {
  const worktree = { root: "/work/shop-feat-cart", main_worktree: "/work/shop" };

  it("counts the worktree's uncommitted files and names its branches no open PR has", () => {
    const s = liveSession({
      work: work({
        ...worktree,
        changes: [
          {
            path: "/work/shop-feat-cart",
            name: "shop",
            own_files: ["a.ts", "b.ts"],
            other_files: 1,
            other_paths: [],
          },
          // Another repo's changes survive the clean-up.
          { path: "/work/api", name: "api", own_files: ["c.go"], other_files: 0, other_paths: [] },
        ],
        unpushed: [
          { path: "/work/shop-feat-cart", name: "shop", branch: "feat/cart" },
          { path: "/work/api", name: "api", branch: "fix/auth" },
        ],
      }),
    });
    expect(cleanupRisk(s)).toEqual({ uncommitted: 3, unpushed: ["feat/cart"] });
  });

  it("falls back to the worktree's branch when the ref names none", () => {
    const s = liveSession({
      work: work({ ...worktree, unpushed: [{ path: "/work/shop-feat-cart", name: "shop" }] }),
    });
    expect(cleanupRisk(s)).toEqual({ uncommitted: 0, unpushed: ["feat/cart"] });
  });

  it("has nothing to lose in a clean, pushed worktree or before the work was read", () => {
    expect(cleanupRisk(liveSession({ work: work(worktree) }))).toBeNull();
    expect(cleanupRisk(liveSession())).toBeNull();
  });
});

describe("changesTip", () => {
  const files = ["a.ts", "b.ts", "c.ts", "d.ts", "e.ts", "f.ts", "g.ts"];

  it("names the session's first five files, counts the rest, and says a click commits", () => {
    const tip = changesTip(
      { path: "/w", name: "w", own_files: files, other_files: 3, other_paths: [] },
      "click",
    );
    expect(tip).toBe(
      "7 uncommitted files this session edited: a.ts, b.ts, c.ts, d.ts, e.ts and 2 more" +
        " · click to ask it to commit them" +
        " · 3 other uncommitted files not from this session's file edits",
    );
  });

  it("says the commit waits for idle, and uses the singular for one file", () => {
    const tip = changesTip(
      { path: "/w", name: "w", own_files: ["a.ts"], other_files: 1, other_paths: [] },
      "idle",
    );
    expect(tip).toBe(
      "1 uncommitted file this session edited: a.ts" +
        " · commit available when the session is idle" +
        " · 1 other uncommitted file not from this session's file edits",
    );
  });

  it("says nothing about committing on a chip that only shows the changes", () => {
    const tip = changesTip(
      { path: "/w", name: "w", own_files: ["a.ts"], other_files: 0, other_paths: [] },
      "none",
    );
    expect(tip).toBe("1 uncommitted file this session edited: a.ts");
  });

  it("offers to review and commit changes the session did not edit itself", () => {
    const changes = { path: "/w", name: "w", own_files: [], other_files: 2, other_paths: [] };
    expect(changesTip(changes, "click")).toBe(
      "2 other uncommitted files not from this session's file edits" +
        " · click to review them and ask it to commit",
    );
    expect(changesTip(changes, "idle")).toBe(
      "2 other uncommitted files not from this session's file edits" +
        " · commit available when the session is idle",
    );
    expect(changesTip(changes, "none")).toBe(
      "2 other uncommitted files not from this session's file edits",
    );
  });
});

describe("prTone", () => {
  it.each([
    ["merged", { state: "MERGED" as const, checks: "failing" as const }],
    ["closed", { state: "CLOSED" as const }],
    ["failing", { checks: "failing" as const }],
    ["failing", { mergeable: "CONFLICTING" as const }],
    ["pending", { checks: "pending" as const, unresolved_threads: 2 }],
    ["attention", { unresolved_threads: 1 }],
    ["attention", { merge_state_status: "BEHIND" }],
    ["attention", { merge_state_status: "BLOCKED" }],
    ["attention", { review_decision: "CHANGES_REQUESTED" as const }],
    ["passing", {}],
    ["neutral", { checks: "none" as const, checks_detail: undefined }],
  ])("is %s for %o", (tone, overrides) => {
    expect(prTone(prStatus(overrides))).toBe(tone);
  });
});

describe("prBadgeState", () => {
  it("shows what an open pull request waits on", () => {
    const state = prBadgeState(
      prStatus({
        draft: true,
        auto_merge: true,
        checks: "failing",
        checks_detail: { passing: 3, failing: 1, pending: 0, total: 4 },
        unresolved_threads: 2,
        review_decision: "APPROVED",
        merge_state_status: "BEHIND",
        mergeable: "CONFLICTING",
        stale_from: "2026-05-01T09:00:00Z",
      }),
    );
    expect(state).toEqual({
      tone: "failing",
      stale: true,
      draft: true,
      queue: "auto",
      checks: { state: "failing", passing: 3, total: 4 },
      unresolved: 2,
      review: "approved",
      behind: true,
      conflicts: true,
    });
  });

  it("prefers the merge queue over auto-merge", () => {
    expect(prBadgeState(prStatus({ in_merge_queue: true, auto_merge: true })).queue).toBe("queued");
  });

  it("shows nothing but its end for a merged pull request", () => {
    const state = prBadgeState(
      prStatus({ state: "MERGED", draft: true, unresolved_threads: 3, mergeable: "CONFLICTING" }),
    );
    expect(state).toMatchObject({
      tone: "merged",
      draft: false,
      checks: null,
      unresolved: 0,
      review: null,
      conflicts: false,
    });
  });
});

describe("prTip", () => {
  it("puts an open pull request's state in words", () => {
    expect(
      prTip(
        prStatus({
          checks: "pending",
          checks_detail: { passing: 2, failing: 0, pending: 1, total: 3 },
          review_decision: "REVIEW_REQUIRED",
          unresolved_threads: 1,
        }),
      ),
    ).toBe("1 pending, 2 passing · Review required · 1 unresolved thread");
  });

  it("dates a status GitHub could not refresh", () => {
    const tip = prTip(prStatus({ state: "MERGED", stale_from: "2026-05-01T09:30:00Z" }));
    expect(tip).toMatch(/^GitHub could not be read: as of .+, Pull request merged$/);
  });

  it("says the state is unknown before GitHub was read", () => {
    expect(prTip(undefined)).toBe("Status not known yet");
  });
});

describe("hidden pull requests", () => {
  it("folds the hidden ones and says when all of them merged", () => {
    const open = sessionPr();
    const merged = sessionPr({ url: "u2", hidden: true, status: prStatus({ state: "MERGED" }) });
    const closed = sessionPr({ url: "u3", hidden: true, status: prStatus({ state: "CLOSED" }) });
    expect(splitPrs([open, merged, closed])).toEqual({ shown: [open], hidden: [merged, closed] });
    expect(hiddenPrsLabel([merged])).toBe("+1 merged");
    expect(hiddenPrsLabel([merged, closed])).toBe("+2 more");
  });
});

describe("fixes", () => {
  it("puts each fix in words", () => {
    expect(fixText({ kind: "failing_checks", blocking: true, count: 2 })).toBe(
      "fix the 2 failing checks",
    );
    expect(fixText({ kind: "failing_checks", blocking: true })).toBe("fix the failing checks");
    expect(fixText({ kind: "unresolved_threads", blocking: false, count: 1 })).toBe(
      "address the 1 unresolved review thread",
    );
    expect(fixText({ kind: "conflicts", blocking: true })).toBe(
      "merge its base branch in and resolve the conflicts",
    );
  });

  it("lists pull requests with fixes, marking those a fix blocks", () => {
    const blocked = sessionPr({
      url: "u1",
      fixes: [
        { kind: "unresolved_threads", blocking: false, count: 1 },
        { kind: "conflicts", blocking: true },
      ],
    });
    const attention = sessionPr({
      url: "u2",
      fixes: [{ kind: "changes_requested", blocking: false }],
    });
    expect(prsToFix([sessionPr(), blocked, attention])).toEqual([
      { pr: blocked, blocking: true },
      { pr: attention, blocking: false },
    ]);
  });
});

describe("nextActionBody", () => {
  it("sends only the kind and its target", () => {
    expect(nextActionBody("merge_pr", "https://github.com/acme/shop/pull/7")).toEqual({
      kind: "merge_pr",
      target: "https://github.com/acme/shop/pull/7",
    });
  });

  it("sends the confirmed files of a commit-all and the checked fixes of a fix", () => {
    expect(nextActionBody("commit_all", "/work/shop", { paths: ["a.ts"] })).toEqual({
      kind: "commit_all",
      target: "/work/shop",
      paths: ["a.ts"],
    });
    expect(
      nextActionBody("fix_pr", "https://github.com/acme/shop/pull/7", { fixes: ["conflicts"] }),
    ).toEqual({
      kind: "fix_pr",
      target: "https://github.com/acme/shop/pull/7",
      fixes: ["conflicts"],
    });
  });
});
