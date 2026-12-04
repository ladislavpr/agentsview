import { LiveService, type LivelivecfgSettings } from "../api/generated/index";
import { ApiError } from "../api/runtime.js";
import { m } from "../i18n/index.js";
import { failureMessage } from "../utils/failure.js";
import { liveRefusal } from "./liveRefusal.js";

export type LiveTerminalChoice = LivelivecfgSettings["default_terminal"];

/** Where new sessions can open, in the order the UI offers them. */
export const LIVE_TERMINALS: readonly LiveTerminalChoice[] = [
  "builtin",
  "iterm",
  "terminal-app",
  "tmux",
];

/** A folder the server takes: absolute, or under the home folder ("~"). */
export function validFolder(path: string): boolean {
  for (const char of path) {
    const code = char.charCodeAt(0);
    if (code < 0x20 || code === 0x7f) return false;
  }
  return (
    path === "~" || path.startsWith("~/") || path.startsWith("/") || /^[A-Za-z]:[\\/]/.test(path)
  );
}

/** The settings as the server stores them: trimmed, no empty or repeated
 * repository folders. */
export function normalizeSettings(settings: LivelivecfgSettings): LivelivecfgSettings {
  const roots: string[] = [];
  for (const root of settings.repo_roots) {
    const clean = root.trim();
    if (clean && !roots.includes(clean)) roots.push(clean);
  }
  return {
    ...settings,
    repo_roots: roots,
    worktree_dir: settings.worktree_dir.trim(),
    create_pr_prompt: settings.create_pr_prompt.trim(),
  };
}

/** The settings to save: the fields the user changed from `base` (the
 * settings the form started from), the server's current values for the
 * rest. The server takes every field at once, so a form saved late would
 * otherwise put back values changed elsewhere meanwhile. */
export function mergeSettings(
  base: LivelivecfgSettings,
  mine: LivelivecfgSettings,
  current: LivelivecfgSettings,
): LivelivecfgSettings {
  const merged = { ...current };
  for (const key of Object.keys(mine) as (keyof LivelivecfgSettings)[]) {
    if (JSON.stringify(mine[key]) !== JSON.stringify(base[key])) {
      (merged as Record<string, unknown>)[key] = mine[key];
    }
  }
  return merged;
}

/**
 * Agent Session Control: the server's [live] settings (repository folders,
 * worktree folder, default terminal, summaries, create-PR prompt), read
 * and saved through `/api/v1/live/settings`. The New session dialog, the
 * summaries and the Live settings panel share them.
 */
class LiveServerSettings {
  current: LivelivecfgSettings | null = $state(null);
  loading = $state(false);
  error: string | null = $state(null);
  /** The server cannot keep these settings (not a local writable daemon). */
  unavailable = $state(false);
  /** The HTTP status of the last failed read; null after a read that
   * succeeded or failed without an answer (the server unreachable). */
  failedStatus: number | null = null;

  #inflight: Promise<LivelivecfgSettings | null> | null = null;

  /** Reads the settings once; `force` reads them again. */
  load(force = false): Promise<LivelivecfgSettings | null> {
    if (this.current && !force) return Promise.resolve(this.current);
    if (this.#inflight) return this.#inflight;
    this.loading = true;
    this.#inflight = (async () => {
      try {
        const settings = await LiveService.getApiV1LiveSettings();
        this.current = settings;
        this.error = null;
        this.failedStatus = null;
        this.unavailable = false;
        return settings;
      } catch (err) {
        this.unavailable = err instanceof ApiError && err.status === 503;
        this.failedStatus = err instanceof ApiError ? err.status : null;
        this.error = liveRefusal(err) ?? failureMessage(err);
        return null;
      } finally {
        this.loading = false;
        this.#inflight = null;
      }
    })();
    return this.#inflight;
  }

  /** Saves the fields `next` changed from `base`, the settings it was
   * edited from, over the server's current ones; resolves null on success,
   * else why it failed. */
  async save(next: LivelivecfgSettings, base: LivelivecfgSettings): Promise<string | null> {
    const mine = normalizeSettings(next);
    try {
      const current = await LiveService.getApiV1LiveSettings();
      const settings = mergeSettings(normalizeSettings(base), mine, current);
      this.current = await LiveService.putApiV1LiveSettings(settings);
      return null;
    } catch (err) {
      if (err instanceof ApiError && err.status === 503) return m.live_lifecycle_unavailable();
      return liveRefusal(err) ?? m.settings_live_save_failed({ detail: failureMessage(err) });
    }
  }
}

export const liveServerSettings = new LiveServerSettings();
