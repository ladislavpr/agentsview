import { showFlash } from "@kenn-io/kit-ui";
import { liveSessions } from "../../stores/live.svelte.js";
import { liveControl } from "../../stores/liveControl.svelte.js";
import { router } from "../../stores/router.svelte.js";
import { sessionTerminal } from "../../stores/sessionTerminal.svelte.js";
import { supportsResume } from "../../utils/resume.js";

/**
 * Agent Session Control: what the palette does to a session besides
 * opening its transcript. A running session focuses its terminal; a Claude
 * session on this machine that is not running resumes in a built-in
 * terminal on its page.
 */
export type PaletteLiveAction = "focus" | "resume";

export function paletteLiveAction(sessionId: string, agent: string): PaletteLiveAction | null {
  if (liveSessions.byId.has(sessionId)) return "focus";
  // Remote sessions ("~" in the ID) cannot be resumed here.
  if (agent === "claude" && supportsResume(agent) && !sessionId.includes("~")) return "resume";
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
  router.navigateToSession(sessionId);
  const failure = await sessionTerminal.resumeHere(sessionId);
  if (failure) showFlash(failure, { tone: "danger" });
}
