import type { LiveImportResponse, LivelegacyBrowserPrefs } from "../../api/generated/index";
import { m } from "../../i18n/index.js";
import type { LivePrefs } from "../../stores/livePrefs.svelte.js";

/** The earlier app's browser-side settings as this app's Live preferences:
 * only the ones this browser has not set (`stored`), and of those only
 * the ones that differ from `current`. A preference set here wins. */
export function browserPrefsPatch(
  prefs: LivelegacyBrowserPrefs,
  current: LivePrefs,
  stored: Partial<LivePrefs>,
): Partial<LivePrefs> {
  const patch: Partial<LivePrefs> = {};
  const take = (key: keyof LivePrefs, value: boolean | undefined) => {
    if (value !== undefined && stored[key] === undefined && value !== current[key]) {
      patch[key] = value;
    }
  };
  take("notifications", prefs.notifications);
  take("sound", prefs.notification_sound);
  take("alwaysNotify", prefs.always_notify);
  take("showHints", prefs.show_keyboard_hints);
  return patch;
}

/** The earlier app's key of the stale threshold, which this app does not
 * take: the server decides when a session is stale. */
export const STALE_THRESHOLD_KEY = "staleThresholdMinutes";

/** Whether importing would change anything here. */
export function importChangesSomething(
  answer: LiveImportResponse,
  current: LivePrefs,
  stored: Partial<LivePrefs>,
): boolean {
  return (
    answer.imported.settings.length > 0 ||
    answer.imported.titles > 0 ||
    Object.keys(browserPrefsPatch(answer.browser_prefs, current, stored)).length > 0
  );
}

/** A Live settings key by its label in the settings form. */
export function settingLabel(key: string): string {
  switch (key) {
    case "repo_roots":
      return m.settings_live_repo_roots();
    case "default_terminal":
      return m.settings_live_default_terminal();
    case "create_pr_prompt":
      return m.settings_live_create_pr_prompt();
    case "ask_before_agent_resume":
      return m.settings_live_ask_resume();
  }
  return key;
}

/** A browser preference by its label in the settings form. */
export function prefLabel(key: keyof LivePrefs): string {
  switch (key) {
    case "notifications":
      return m.settings_live_notifications();
    case "sound":
      return m.settings_live_sound();
    case "alwaysNotify":
      return m.settings_live_always_notify();
    case "showHints":
      return m.settings_live_hints();
  }
}

/** Why the import left something out; an unknown code as the server sent it. */
export function skipReason(reason: string): string {
  switch (reason) {
    case "already_set":
      return m.settings_live_import_reason_already_set();
    case "unsupported_terminal":
      return m.settings_live_import_reason_unsupported_terminal();
    case "invalid":
      return m.settings_live_import_reason_invalid();
    case "default":
      return m.settings_live_import_reason_default();
    case "not_carried_over":
      return m.settings_live_import_reason_not_carried_over();
    case "unreadable":
      return m.settings_live_import_reason_unreadable();
    case "full":
      return m.settings_live_import_reason_full();
  }
  return reason;
}
