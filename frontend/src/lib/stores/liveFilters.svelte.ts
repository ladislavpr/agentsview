import type { LiveSessionStatus } from "../api/generated/index";
import { toggled, type LiveFilter } from "../components/live/liveFilter.js";

/**
 * The live page's filters, and the terminals the sidebar shows running
 * sessions of. They stay while the app runs, so leaving a page and coming
 * back keeps them, and start empty with each launch: a filter kept across
 * launches could hide every session with nothing on screen to say why.
 */
class LiveFilters implements LiveFilter {
  terminals: ReadonlySet<string> = $state(new Set());
  statuses: ReadonlySet<LiveSessionStatus> = $state(new Set());
  projects: ReadonlySet<string> = $state(new Set());
  query = $state("");
  /** The sidebar's terminal filter, apart from the live page's. */
  sidebarTerminals: ReadonlySet<string> = $state(new Set());

  /** The choices made in the filter menu (terminals and projects). */
  get menuCount(): number {
    return this.terminals.size + this.projects.size;
  }

  toggleSidebarTerminal(value: string) {
    this.sidebarTerminals = toggled(this.sidebarTerminals, value);
  }

  toggleTerminal(value: string) {
    this.terminals = toggled(this.terminals, value);
  }

  toggleStatus(value: LiveSessionStatus) {
    this.statuses = toggled(this.statuses, value);
  }

  toggleProject(value: string) {
    this.projects = toggled(this.projects, value);
  }

  clearMenu() {
    this.terminals = new Set();
    this.projects = new Set();
  }

  clear() {
    this.clearMenu();
    this.statuses = new Set();
    this.query = "";
  }
}

export const liveFilters = new LiveFilters();
