import { showFlash } from "@kenn-io/kit-ui";
import { SessionsService, type ResumeRequest } from "../../api/generated/index.js";
import { ApiError } from "../../api/runtime.js";
import { m } from "../../i18n/index.js";
import { liveSessions } from "../../stores/live.svelte.js";
import { liveControl } from "../../stores/liveControl.svelte.js";
import { liveServerSettings } from "../../stores/liveServerSettings.svelte.js";
import { router } from "../../stores/router.svelte.js";
import { sessionTerminal } from "../../stores/sessionTerminal.svelte.js";
import { failureMessage } from "../../utils/failure.js";
import { terminalChoiceLabel } from "../live/liveView.js";

/**
 * Agent Session Control: what the palette does to a session besides
 * opening its transcript. A running session focuses its terminal; a Claude
 * session on this machine that is not running resumes where new sessions
 * open (the [live] default_terminal setting).
 */
export type PaletteLiveAction = "focus" | "resume";

/** The resume openers of the default terminals that have one. The
 * built-in terminal resumes on the session page, and so does tmux, which
 * has no resume opener. */
const RESUME_OPENERS: Partial<Record<string, string>> = {
  iterm: "iterm2",
  "terminal-app": "terminal",
};

export function paletteLiveAction(sessionId: string, agent: string): PaletteLiveAction | null {
  // Until a snapshot says which sessions run, a running one would read as
  // ended and offer a second claude on its transcript.
  if (!liveSessions.scannedAt || liveSessions.unavailable) return null;
  const live = liveSessions.byId.get(sessionId);
  // A finished one's process is gone: it resumes.
  if (live && live.status !== "finished") return "focus";
  // Remote sessions ("~" in the ID) cannot be resumed here.
  if (agent === "claude" && !sessionId.includes("~")) return "resume";
  return null;
}

export async function runPaletteLiveAction(
  sessionId: string,
  action: PaletteLiveAction,
): Promise<void> {
  if (action === "focus") {
    // A focus already under way answers false without an error.
    if (!(await liveControl.run(sessionId, "focus"))) {
      const error = liveControl.state(sessionId).error;
      if (error) showFlash(error, { tone: "danger" });
    }
    return;
  }
  const terminal = (await liveServerSettings.load())?.default_terminal ?? "builtin";
  const opener = RESUME_OPENERS[terminal];
  if (opener) {
    await resumeIn(sessionId, opener, terminalChoiceLabel(terminal));
    return;
  }
  router.navigateToSession(sessionId);
  const failure = await sessionTerminal.resumeHere(sessionId);
  if (failure) showFlash(failure, { tone: "danger" });
}

async function resumeIn(sessionId: string, opener: string, name: string): Promise<void> {
  let detail: string;
  try {
    const resp = await SessionsService.postApiV1SessionsByIdResume({ id: sessionId }, {
      opener_id: opener,
    } satisfies ResumeRequest);
    if (resp.launched) {
      showFlash(m.session_breadcrumb_resumed_in({ target: resp.terminal ?? name }), {
        tone: "success",
      });
      return;
    }
    detail = resp.error || m.session_breadcrumb_failed();
  } catch (err) {
    if (err instanceof ApiError && err.status === 409 && err.code === "session_running") {
      showFlash(m.live_resume_running(), { tone: "danger" });
      return;
    }
    detail = failureMessage(err);
  }
  showFlash(m.palette_live_resume_failed({ terminal: name, detail }), { tone: "danger" });
}
