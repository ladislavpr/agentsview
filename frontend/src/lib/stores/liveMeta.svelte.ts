import { LiveService, type LivelifecycleMeta, type LiveSession } from "../api/generated/index";
import { m } from "../i18n/index.js";
import { failureMessage } from "../utils/failure.js";
import { liveRefusal } from "./liveRefusal.js";
import { sessionTitle } from "../components/live/liveView.js";

/** The longest title and description the server keeps (in characters). */
export const META_TITLE_MAX = 200;
export const META_DESCRIPTION_MAX = 2000;

/**
 * Agent Session Control: titles and descriptions set for running sessions
 * in place of what discovery found, kept by the server
 * (`/api/v1/live/meta`). Only Claude Code session IDs take one; a session
 * listed as `pid-<pid>` has none yet.
 */
class LiveMeta {
  byId: Record<string, LivelifecycleMeta> = $state({});
  /** The session whose title is being edited, if any. */
  editing: string | null = $state(null);

  #loaded = false;

  /** Reads the overrides; a failure leaves the sessions' own titles. */
  async load(force = false): Promise<void> {
    if (this.#loaded && !force) return;
    this.#loaded = true;
    try {
      const response = await LiveService.getApiV1LiveMeta();
      this.byId = response.meta ?? {};
    } catch {
      this.#loaded = false;
    }
  }

  title(session: LiveSession): string {
    return this.byId[session.id]?.title?.trim() || sessionTitle(session);
  }

  description(session: LiveSession): string | null {
    return this.byId[session.id]?.description?.trim() || null;
  }

  /** Saves both fields (empty clears one); resolves null on success, else
   * why it failed. */
  async save(id: string, title: string, description: string): Promise<string | null> {
    try {
      const meta = await LiveService.putApiV1LiveSessionsByIdMeta(
        { id },
        { title: title.trim(), description: description.trim() },
      );
      const next = { ...this.byId };
      if (meta.title || meta.description) next[id] = meta;
      else delete next[id];
      this.byId = next;
      return null;
    } catch (err) {
      return liveRefusal(err) ?? m.live_meta_failed({ detail: failureMessage(err) });
    }
  }
}

export const liveMeta = new LiveMeta();
