/**
 * What a page that hosts agentsview asks of it, such as a desktop app that
 * shows agentsview in a web view beside its own terminal. The host sends an
 * `agentsview:embed` event on `window` with:
 *
 * - `layout`: "sidebar" shows only the session list, at any width, without the
 *   header and status bar; "full" (the default) shows everything.
 * - `resumeUrl` and `resumeLabel`: a link the Resume menu offers first, with
 *   `{session_id}` replaced by the session's id. The host handles the link, for
 *   example by resuming the session in its own terminal.
 *
 * agentsview answers by setting `data-embed-layout` on the root element, so a
 * host can tell this version from one without the API.
 */
export type EmbedLayout = "full" | "sidebar";

const SESSION_ID_PLACEHOLDER = "{session_id}";

/** A link to a host app (`myapp://...`) or a web page, never script or data. */
function isHostLink(url: string): boolean {
  const scheme = /^([a-z][a-z0-9+.-]*):\/\//i.exec(url)?.[1]?.toLowerCase();
  return scheme !== undefined && scheme !== "javascript" && scheme !== "data";
}

class EmbedStore {
  layout: EmbedLayout = $state("full");
  resumeUrl: string | null = $state(null);
  resumeLabel: string | null = $state(null);

  /** Take an `agentsview:embed` event's detail; anything malformed is ignored. */
  apply(detail: unknown) {
    if (typeof detail !== "object" || detail === null) return;
    const { layout, resumeUrl, resumeLabel } = detail as Record<string, unknown>;
    if (layout === "full" || layout === "sidebar") this.layout = layout;
    if (
      typeof resumeUrl === "string" &&
      resumeUrl.includes(SESSION_ID_PLACEHOLDER) &&
      isHostLink(resumeUrl) &&
      typeof resumeLabel === "string" &&
      resumeLabel.trim() !== ""
    ) {
      this.resumeUrl = resumeUrl;
      this.resumeLabel = resumeLabel.trim();
    }
    document.documentElement.dataset.embedLayout = this.layout;
  }

  /** The host's resume link for a session, or null when the host offers none. */
  resumeLink(sessionId: string): string | null {
    return this.resumeUrl === null
      ? null
      : this.resumeUrl.replaceAll(SESSION_ID_PLACEHOLDER, encodeURIComponent(sessionId));
  }
}

export const embed = new EmbedStore();

if (typeof window !== "undefined") {
  window.addEventListener("agentsview:embed", (event) => {
    embed.apply((event as CustomEvent<unknown>).detail);
  });
}
