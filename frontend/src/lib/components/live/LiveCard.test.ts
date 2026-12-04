// @vitest-environment jsdom
import { afterEach, describe, expect, it } from "vite-plus/test";
import { flushSync, mount, unmount } from "svelte";
import type { LiveSession } from "../../api/generated/index";
import { liveControl } from "../../stores/liveControl.svelte.js";
import { router } from "../../stores/router.svelte.js";
import LiveCard from "./LiveCard.svelte";

let component: ReturnType<typeof mount> | undefined;

afterEach(() => {
  if (component) unmount(component);
  component = undefined;
  document.body.innerHTML = "";
  window.history.replaceState(null, "", "/");
});

function session(overrides: Partial<LiveSession> = {}): LiveSession {
  return {
    id: "0b6c3a52-1111-4222-8333-944455556666",
    pid: 4242,
    cwd: "/work/shop",
    project: "shop",
    branch: "feat/cart",
    status: "working",
    status_from_registry: true,
    title: "Add the cart page",
    last_activity: new Date().toISOString(),
    preview: {
      assistant_is_newer: true,
      last_user_message: "add a cart page",
      last_assistant_text: "The cart page renders the items.",
      last_tools: [],
      message_count: 6,
    },
    pending_tool_use: false,
    stale: false,
    orphaned: false,
    terminal: { app: "ghostty", app_name: "Ghostty" },
    ...overrides,
  };
}

function render(s: LiveSession) {
  component = mount(LiveCard, { target: document.body, props: { session: s, now: Date.now() } });
  flushSync();
  return document.querySelector<HTMLElement>(".live-card")!;
}

describe("LiveCard", () => {
  it("shows the session's identity, status and newer assistant text", () => {
    const card = render(session());
    expect(card.querySelector(".live-card__title")!.textContent).toBe("Add the cart page");
    expect(card.querySelector(".live-status")!.textContent!.trim()).toBe("Working");
    expect(card.querySelector(".live-card__meta")!.textContent).toContain("shop");
    expect(card.querySelector(".live-card__meta")!.textContent).toContain("feat/cart");
    expect(card.querySelector(".live-card__terminal")!.textContent!.trim()).toBe("Ghostty");
    const preview = card.querySelector<HTMLElement>(".live-card__preview")!;
    expect(preview.dataset.role).toBe("assistant");
    expect(preview.textContent).toContain("The cart page renders the items.");
    expect(card.textContent).not.toContain("add a cart page");
  });

  it("shows no branch for a session outside a git branch", () => {
    const card = render(session({ branch: "HEAD" }));
    expect(card.querySelector(".live-card__branch")).toBeNull();
    expect(card.querySelector(".live-card__meta")!.textContent).not.toContain("HEAD");
  });

  it("shows the user's message when it is the newer one", () => {
    const card = render(
      session({
        status: "idle",
        preview: { ...session().preview, assistant_is_newer: false },
      }),
    );
    const preview = card.querySelector<HTMLElement>(".live-card__preview")!;
    expect(preview.dataset.role).toBe("user");
    expect(preview.textContent).toContain("add a cart page");
  });

  it("puts a pending approval and its tool call up front", () => {
    const card = render(
      session({
        status: "waiting",
        pending_tool_use: true,
        preview: {
          ...session().preview,
          last_tools: [{ name: "Bash", input: "rm -rf build", warnings: ["rm -rf"] }],
        },
      }),
    );
    const waiting = card.querySelector<HTMLElement>(".live-card__waiting")!;
    expect(waiting.dataset.waiting).toBe("approval");
    expect(waiting.textContent).toContain("Waiting for approval");
    expect(waiting.querySelector(".live-tool__name")!.textContent).toBe("Bash");
    expect(waiting.querySelector(".live-tool__input")!.textContent).toBe("rm -rf build");
    expect(waiting.querySelector(".live-tool__warning")!.textContent!.trim()).toBe("rm -rf");
    expect(card.classList).toContain("live-card--waiting");
  });

  it("shows a question asked with a tool, without Approve and Reject", () => {
    const card = render(
      session({
        status: "waiting",
        pending_tool_use: true,
        preview: {
          ...session().preview,
          last_tools: [{ name: "AskUserQuestion", input: "Which branch?", warnings: [] }],
        },
      }),
    );
    const waiting = card.querySelector<HTMLElement>(".live-card__waiting")!;
    expect(waiting.dataset.waiting).toBe("question");
    expect(waiting.textContent).toContain("Asks you a question");
    expect(waiting.querySelector(".live-tool__input")!.textContent).toBe("Which branch?");
    const buttons = [...card.querySelectorAll("button")].map((b) => b.textContent!.trim());
    expect(buttons).not.toContain("Approve");
    expect(buttons).not.toContain("Reject");
    expect(buttons).not.toContain("Focus terminal");
    expect(buttons).toContain("Answer in terminal");
    expect(card.classList).toContain("live-card--question");
  });

  it("asks for a reply, without tool calls, when waiting on a question", () => {
    const card = render(
      session({
        status: "waiting",
        preview: {
          ...session().preview,
          last_tools: [{ name: "Read", input: "README.md", warnings: [] }],
        },
      }),
    );
    const waiting = card.querySelector<HTMLElement>(".live-card__waiting")!;
    expect(waiting.textContent).toContain("Waiting for your reply");
    expect(card.querySelector(".live-tool")).toBeNull();
  });

  it("lists the running tool calls of a working session", () => {
    const card = render(
      session({
        preview: {
          ...session().preview,
          last_tools: [{ name: "Edit", input: "src/cart.ts", warnings: [] }],
        },
      }),
    );
    expect(card.querySelector(".live-card__waiting")).toBeNull();
    expect(card.querySelector(".live-card__tools .live-tool__name")!.textContent).toBe("Edit");
  });

  it("marks stale and orphaned sessions", () => {
    const card = render(session({ status: "idle", stale: true, orphaned: true }));
    const flags = [...card.querySelectorAll(".live-flag")].map((f) => f.textContent!.trim());
    expect(flags).toEqual(["Stale", "Orphaned"]);
    expect(card.classList).toContain("live-card--stale");
  });

  it("opens the session's transcript in the app from its title", () => {
    const s = session();
    const card = render(s);
    const link = card.querySelector<HTMLAnchorElement>(".live-card__link")!;
    expect(link.getAttribute("href")).toBe(`/sessions/${s.id}`);
    expect(link.getAttribute("title")).toBe("Open the transcript: Add the cart page");
    link.click();
    expect(router.sessionId).toBe(s.id);
    expect(window.location.pathname).toBe(`/sessions/${s.id}`);
  });

  it("offers no link before the session has an id", () => {
    const card = render(session({ id: "pid-4242" }));
    expect(card.querySelector("a")).toBeNull();
    expect(card.querySelector(".live-card__title")!.textContent!.trim()).toBe("Add the cart page");
  });

  it("selects the card on a click, and shows its number key when given one", () => {
    const s = session({ id: "a1b2c3d4-0000-4000-8000-000000000001" });
    component = mount(LiveCard, {
      target: document.body,
      props: { session: s, now: Date.now(), shortcut: 3 },
    });
    flushSync();
    const card = document.querySelector<HTMLElement>(".live-card")!;
    expect(card.querySelector(".live-card__key")!.textContent).toBe("3");
    expect(card.getAttribute("aria-current")).toBeNull();
    card.querySelector<HTMLElement>(".live-card__preview")!.click();
    flushSync();
    expect(liveControl.selectedId).toBe(s.id);
    expect(card.getAttribute("aria-current")).toBe("true");
    liveControl.select(null);
  });

  it("names and describes each card from its own elements when two sessions share a process", () => {
    // A cleared conversation goes on in the same process under a new id.
    const work = {
      root: "/work/shop",
      branch: "feat/cart",
      changes: [],
      prs: [],
      repos: [],
      unpushed: [{ name: "shop", path: "/work/shop", branch: "feat/cart" }],
    };
    const first = session({ title: "Old conversation", work });
    const second = session({
      id: "0b6c3a52-1111-4222-8333-944455557777",
      title: "New conversation",
      work,
    });
    const others = [first, second].map((s) =>
      mount(LiveCard, { target: document.body, props: { session: s, now: Date.now() } }),
    );
    flushSync();
    try {
      const cards = [...document.querySelectorAll<HTMLElement>(".live-card")];
      expect(cards).toHaveLength(2);
      for (const card of cards) {
        const refs = [...card.querySelectorAll<HTMLElement>("[aria-describedby]")].flatMap((el) =>
          el.getAttribute("aria-describedby")!.split(" "),
        );
        refs.push(card.getAttribute("aria-labelledby")!);
        // The working sessions explain why Open PR waits.
        expect(refs.length).toBeGreaterThan(1);
        for (const id of refs) {
          expect(card.contains(document.getElementById(id))).toBe(true);
        }
      }
      const label = (card: HTMLElement) =>
        document.getElementById(card.getAttribute("aria-labelledby")!)!.textContent;
      expect(cards.map(label)).toEqual(["Old conversation", "New conversation"]);
    } finally {
      for (const c of others) unmount(c);
    }
  });
});
