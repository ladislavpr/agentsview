import { ApiError } from "../api/runtime.js";
import { m } from "../i18n/index.js";

/**
 * The message for a live request the server refused for a reason the user
 * can act on: a caller not on this machine (403: the live routes that start,
 * end, clean up or drive sessions, and the settings, answer only this
 * machine's own app), or a 409 code of the session lifecycle. Null for any
 * other failure, which keeps its own wording.
 */
export function liveRefusal(err: unknown): string | null {
  if (!(err instanceof ApiError)) return null;
  if (err.status === 403) return m.live_error_local_only();
  if (err.status !== 409) return null;
  switch (err.code) {
    case "not_app_worktree":
      return m.live_error_not_app_worktree();
    case "recently_started":
      return m.live_error_recently_started();
    case "worktree_in_use":
      return m.live_error_worktree_in_use();
    case "branch_exists":
      return m.live_error_branch_exists();
    case "branch_checked_out":
      return m.live_error_branch_checked_out();
    case "worktree_has_submodules":
      return m.live_error_worktree_has_submodules();
  }
  return null;
}
