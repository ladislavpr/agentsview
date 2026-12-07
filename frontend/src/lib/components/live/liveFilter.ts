import type { LiveSession, LiveSessionStatus } from "../../api/generated/index";
import { projectKey, projectLabel, terminalAppName, terminalChoiceLabel } from "./liveView.js";

/** One choice in a filter: what it matches, its name, and how many of
 * the sessions it matches. */
export interface LiveFilterOption {
  value: string;
  label: string;
  count: number;
}

/** What the live page shows: sessions that match every part that is set.
 * An empty set or query matches every session. */
export interface LiveFilter {
  terminals: ReadonlySet<string>;
  statuses: ReadonlySet<LiveSessionStatus>;
  projects: ReadonlySet<string>;
  query: string;
}

/** The terminal app a session runs in, as the filters match it. */
export function terminalKey(session: LiveSession): string {
  return session.terminal.app;
}

/** The name of a terminal no session runs in any more: the apps the app
 * can open sessions in by name, any other by its ID. */
function terminalName(app: string): string {
  return app === "builtin" || app === "iterm" || app === "terminal-app"
    ? terminalChoiceLabel(app)
    : app;
}

/**
 * The choices a filter offers for these sessions, by name. A chosen value
 * no session has any more stays, with a count of 0, so it can still be
 * cleared.
 */
function optionsBy(
  sessions: readonly LiveSession[],
  chosen: ReadonlySet<string>,
  key: (session: LiveSession) => string,
  label: (session: LiveSession) => string,
  fallbackLabel: (value: string) => string,
): LiveFilterOption[] {
  const options = new Map<string, LiveFilterOption>();
  for (const session of sessions) {
    const value = key(session);
    const option = options.get(value);
    if (option) option.count++;
    else options.set(value, { value, label: label(session), count: 1 });
  }
  for (const value of chosen) {
    if (!options.has(value)) options.set(value, { value, label: fallbackLabel(value), count: 0 });
  }
  return [...options.values()].sort((a, b) => a.label.localeCompare(b.label));
}

export function terminalOptions(
  sessions: readonly LiveSession[],
  chosen: ReadonlySet<string>,
): LiveFilterOption[] {
  return optionsBy(sessions, chosen, terminalKey, terminalAppName, terminalName);
}

export function projectOptions(
  sessions: readonly LiveSession[],
  chosen: ReadonlySet<string>,
): LiveFilterOption[] {
  return optionsBy(sessions, chosen, projectKey, projectLabel, (value) => value);
}

/** Whether a session shows under the filter. `title` is the title the
 * card shows, which the query matches along with the project, branch and
 * folder. */
export function matchesLiveFilter(
  session: LiveSession,
  filter: LiveFilter,
  title: string,
): boolean {
  if (filter.terminals.size > 0 && !filter.terminals.has(terminalKey(session))) return false;
  if (filter.statuses.size > 0 && !filter.statuses.has(session.status)) return false;
  if (filter.projects.size > 0 && !filter.projects.has(projectKey(session))) return false;
  const query = filter.query.trim().toLocaleLowerCase();
  if (!query) return true;
  return [title, session.project, session.branch ?? "", session.cwd].some((text) =>
    text.toLocaleLowerCase().includes(query),
  );
}

/** The set with the value added, or removed when it was there. */
export function toggled<T>(set: ReadonlySet<T>, value: T): Set<T> {
  const next = new Set(set);
  if (!next.delete(value)) next.add(value);
  return next;
}
