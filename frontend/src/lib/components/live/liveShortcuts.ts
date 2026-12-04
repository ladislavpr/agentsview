import type { LiveSession } from "../../api/generated/index";
import { isComposingKey } from "../../search/find-input.js";
import { canApprove, canReply, type LiveAction } from "../../stores/liveControl.svelte.js";
import type { LiveViewMode } from "./liveView.js";

/** What the Live view's shortcuts read and drive. */
export interface LiveShortcutTarget {
  /** The shown sessions in the order the page draws them. */
  sessions(): readonly LiveSession[];
  selectedId(): string | null;
  select(id: string | null): void;
  act(session: LiveSession, action: Exclude<LiveAction, "reply">): void;
  /** Focuses the session's reply box. */
  reply(session: LiveSession): void;
  staleCount(): number;
  toggleHideStale(): void;
  setViewMode(mode: LiveViewMode): void;
  /** Opens the New session dialog. */
  newSession(): void;
  /** True while a modal (command palette, dialog) has the keyboard. */
  blocked(): boolean;
}

const TEXT_ENTRY = "input, textarea, select, [contenteditable]:not([contenteditable='false'])";
// Popups and widgets that take letters and digits as well (type-ahead).
const POPUP =
  "[role='menu'], [role='menubar'], [role='listbox'], [role='grid'], [role='tree'], [role='dialog']";
// Widgets that move their own selection with the arrow keys.
const ARROW_OWNERS = `${POPUP}, [role='radiogroup'], [role='tablist'], [role='slider']`;
// Elements Enter activates by itself.
const ACTIVATES = "button, a[href], summary, [role='button'], [role='link'], [role='menuitem']";

function within(target: EventTarget | null, selector: string): boolean {
  return target instanceof Element && target.closest(selector) !== null;
}

/**
 * Handles one key press for the Live view. Returns true when the key was
 * the view's (and its default is prevented). Keys typed into a field, into
 * a widget that owns them, or under a modal are left alone, and so is any
 * key another handler already took.
 *
 * 1–9 select (again: clear), arrows move the selection, Enter focuses the
 * selected session's terminal, A / X approve / reject its prompt, R moves
 * to its reply box, S hides or shows stale sessions, Ctrl+1 / Ctrl+2 switch
 * grid and list, N opens the New session dialog. Escape is `handleLiveEscape`'s.
 */
export function handleLiveKey(event: KeyboardEvent, target: LiveShortcutTarget): boolean {
  if (event.defaultPrevented || isComposingKey(event) || target.blocked()) return false;
  if (within(event.target, TEXT_ENTRY) || within(event.target, POPUP)) return false;

  const take = () => {
    event.preventDefault();
    return true;
  };

  // By key position: on some layouts the digits need Shift, and e.key is
  // then the symbol. The desktop shell keeps Cmd+digit for itself.
  if (event.ctrlKey && !event.metaKey && !event.altKey) {
    if (event.code === "Digit1") {
      target.setViewMode("grid");
      return take();
    }
    if (event.code === "Digit2") {
      target.setViewMode("list");
      return take();
    }
    return false;
  }
  if (event.metaKey || event.ctrlKey || event.altKey || event.shiftKey) return false;

  const sessions = target.sessions();
  const selectedId = target.selectedId();
  const index = selectedId === null ? -1 : sessions.findIndex((s) => s.id === selectedId);
  const selected = index >= 0 ? sessions[index]! : null;
  const key = event.key;

  if (key >= "1" && key <= "9" && key.length === 1) {
    const next = sessions[Number(key) - 1];
    if (!next) return false;
    target.select(next.id === selectedId ? null : next.id);
    return take();
  }

  if (key === "ArrowDown" || key === "ArrowRight" || key === "ArrowUp" || key === "ArrowLeft") {
    if (sessions.length === 0 || within(event.target, ARROW_OWNERS)) return false;
    const forward = key === "ArrowDown" || key === "ArrowRight";
    let next: number;
    if (index < 0) next = forward ? 0 : sessions.length - 1;
    else next = (index + (forward ? 1 : -1) + sessions.length) % sessions.length;
    target.select(sessions[next]!.id);
    return take();
  }

  switch (key.toLowerCase()) {
    case "s":
      // Taken also when nothing is stale, so the archive's own S (star
      // the open session) never fires from this page.
      if (target.staleCount() > 0) target.toggleHideStale();
      return take();
    case "enter":
      if (!selected || within(event.target, ACTIVATES)) return false;
      target.act(selected, "focus");
      return take();
    case "a":
      if (!selected || !canApprove(selected)) return false;
      target.act(selected, "approve");
      return take();
    case "x":
      if (!selected || !canApprove(selected)) return false;
      target.act(selected, "reject");
      return take();
    case "r":
      if (!selected || !canReply(selected)) return false;
      target.reply(selected);
      return take();
    case "n":
      target.newSession();
      return take();
  }
  return false;
}

/** Escape clears the selection, unless something above the page (a menu,
 * a modal) took it first. */
export function handleLiveEscape(event: KeyboardEvent, target: LiveShortcutTarget): boolean {
  if (event.key !== "Escape" || event.defaultPrevented || target.blocked()) return false;
  if (within(event.target, TEXT_ENTRY) || target.selectedId() === null) return false;
  target.select(null);
  return true;
}

/**
 * Registers the Live view's shortcuts until the returned function runs.
 * They listen on the window in the capture phase, ahead of the app's
 * global single-key shortcuts (R syncs, S stars the open session), which
 * then see the key as taken. Escape listens in the bubble phase instead,
 * so an open menu closes before the selection clears.
 */
export function registerLiveShortcuts(target: LiveShortcutTarget): () => void {
  const onKey = (event: KeyboardEvent) => {
    if (event.key !== "Escape") handleLiveKey(event, target);
  };
  const onEscape = (event: KeyboardEvent) => {
    handleLiveEscape(event, target);
  };
  window.addEventListener("keydown", onKey, true);
  window.addEventListener("keydown", onEscape);
  return () => {
    window.removeEventListener("keydown", onKey, true);
    window.removeEventListener("keydown", onEscape);
  };
}
