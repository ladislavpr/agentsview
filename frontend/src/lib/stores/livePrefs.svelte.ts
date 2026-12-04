/**
 * The Live view's preferences: notifications, their sound, and the keyboard
 * hints bar.
 *
 * Agent Session Control: kept in this browser's localStorage for now. The
 * plan puts them in a `[live]` table of config.toml, but nothing on the
 * server reads them yet, so they stay client-side until something does.
 */
export interface LivePrefs {
  /** Desktop notifications when a session needs you or finishes a turn. */
  notifications: boolean;
  /** A short two-tone chime with each of those changes. */
  sound: boolean;
  /** Notify also while this window has focus. */
  alwaysNotify: boolean;
  /** The keyboard shortcuts bar under the Live view. */
  showHints: boolean;
}

export const LIVE_PREFS_KEY = "agentsview-live-prefs";

const DEFAULTS: LivePrefs = {
  notifications: true,
  sound: true,
  alwaysNotify: false,
  showHints: true,
};

function load(): LivePrefs {
  if (typeof localStorage === "undefined") return { ...DEFAULTS };
  try {
    const stored: unknown = JSON.parse(localStorage.getItem(LIVE_PREFS_KEY) ?? "{}");
    const prefs = { ...DEFAULTS };
    if (stored !== null && typeof stored === "object") {
      for (const key of Object.keys(DEFAULTS) as (keyof LivePrefs)[]) {
        const value = (stored as Record<string, unknown>)[key];
        if (typeof value === "boolean") prefs[key] = value;
      }
    }
    return prefs;
  } catch {
    return { ...DEFAULTS };
  }
}

class LivePrefsStore {
  current: LivePrefs = $state(load());

  set<K extends keyof LivePrefs>(key: K, value: LivePrefs[K]) {
    this.merge({ [key]: value });
  }

  /** Sets several preferences at once. */
  merge(patch: Partial<LivePrefs>) {
    this.current = { ...this.current, ...patch };
    if (typeof localStorage !== "undefined") {
      localStorage.setItem(LIVE_PREFS_KEY, JSON.stringify(this.current));
    }
  }
}

export const livePrefs = new LivePrefsStore();
