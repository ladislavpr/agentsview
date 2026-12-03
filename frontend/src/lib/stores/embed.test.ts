import { afterEach, describe, expect, it } from "vite-plus/test";
import { embed } from "./embed.svelte.js";

function send(detail: unknown) {
  window.dispatchEvent(new CustomEvent("agentsview:embed", { detail }));
}

afterEach(() => {
  embed.layout = "full";
  embed.resumeUrl = null;
  embed.resumeLabel = null;
  delete document.documentElement.dataset.embedLayout;
});

describe("embed", () => {
  it("takes the host's layout and answers on the root element", () => {
    send({ layout: "sidebar" });
    expect(embed.layout).toBe("sidebar");
    expect(document.documentElement.dataset.embedLayout).toBe("sidebar");

    send({ layout: "full" });
    expect(embed.layout).toBe("full");
    expect(document.documentElement.dataset.embedLayout).toBe("full");
  });

  it("builds the host's resume link with the session id", () => {
    send({ resumeUrl: "host-app://resume/{session_id}", resumeLabel: " Resume here " });
    expect(embed.resumeLabel).toBe("Resume here");
    expect(embed.resumeLink("abc 1")).toBe("host-app://resume/abc%201");
  });

  it("ignores links that could run script, lack the id, or have no label", () => {
    for (const detail of [
      { resumeUrl: "javascript://x/{session_id}", resumeLabel: "Go" },
      { resumeUrl: "data://x/{session_id}", resumeLabel: "Go" },
      { resumeUrl: "host-app://resume", resumeLabel: "Go" },
      { resumeUrl: "host-app://resume/{session_id}", resumeLabel: " " },
      { resumeUrl: "host-app://resume/{session_id}" },
    ]) {
      send(detail);
      expect(embed.resumeLink("x")).toBeNull();
    }
  });

  it("ignores a malformed event", () => {
    send(null);
    send("sidebar");
    send({ layout: "wide" });
    expect(embed.layout).toBe("full");
  });
});
