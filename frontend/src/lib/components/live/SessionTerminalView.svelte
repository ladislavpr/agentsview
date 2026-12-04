<script lang="ts">
  import { SegmentedControl } from "@kenn-io/kit-ui";
  import type { Snippet } from "svelte";
  import { m } from "../../i18n/index.js";
  import { sessionTerminal, type SessionView } from "../../stores/sessionTerminal.svelte.js";
  import SessionTerminal from "./SessionTerminal.svelte";

  /**
   * Agent Session Control: the session page's Transcript / Terminal switch.
   * It shows for a session that runs, or whose built-in terminal was opened
   * here (Resume here, Focus); otherwise the page is the transcript alone.
   */
  interface Props {
    sessionId: string;
    /** The session's agent, once its details loaded. */
    agent: string | undefined;
    transcript: Snippet;
  }

  let { sessionId, agent, transcript }: Props = $props();

  const offers = $derived(sessionTerminal.offersTerminal(sessionId));
  const view = $derived(offers ? sessionTerminal.view(sessionId) : "transcript");
  /** The session whose terminal showed: its pane stays mounted, hidden,
   * while the transcript shows, so switching back neither reattaches nor
   * replays the output. Leaving the session drops it. */
  let terminalShownFor: string | null = $state(null);
  const terminalMounted = $derived(
    offers && (view === "terminal" || terminalShownFor === sessionId),
  );

  $effect(() => {
    if (view === "terminal") terminalShownFor = sessionId;
  });

  // Leaving the session forgets the ended terminal kept readable on it.
  $effect(() => {
    const id = sessionId;
    return () => sessionTerminal.leave(id);
  });
  // Remote sessions have host-prefixed IDs (host~rawID): they run elsewhere.
  const canResume = $derived(agent === "claude" && !sessionId.includes("~"));

  const options = $derived([
    { value: "transcript", label: m.live_session_view_transcript() },
    { value: "terminal", label: m.live_session_view_terminal() },
  ]);
</script>

{#if offers}
  <div class="session-view-bar">
    <SegmentedControl
      {options}
      value={view}
      ariaLabel={m.live_session_view_label()}
      onchange={(value) => sessionTerminal.setView(sessionId, value as SessionView)}
    />
  </div>
{/if}
{#if terminalMounted}
  <div class="session-terminal" hidden={view !== "terminal"}>
    {#key sessionId}
      <SessionTerminal {sessionId} {canResume} />
    {/key}
  </div>
{/if}
{#if view !== "terminal"}
  {@render transcript()}
{/if}

<style>
  .session-view-bar {
    display: flex;
    align-items: center;
    flex-shrink: 0;
    padding: 6px 12px;
    border-bottom: 1px solid var(--border-muted);
  }

  .session-terminal {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
  }

  .session-terminal[hidden] {
    display: none;
  }
</style>
