<script lang="ts">
  import { Button, EmptyState, Spinner } from "@kenn-io/kit-ui";
  import { m } from "../../i18n/index.js";
  import { CirclePlayIcon, SquareTerminalIcon } from "../../icons.js";
  import { liveControl } from "../../stores/liveControl.svelte.js";
  import { sessionTerminal } from "../../stores/sessionTerminal.svelte.js";
  import TerminalPane from "./TerminalPane.svelte";
  import { terminalLabel } from "./liveView.js";

  /**
   * The session page's Terminal view: the session's built-in terminal, or
   * what keeps it from showing here. Mounted per session, so a terminal
   * that ended while it showed stays readable until the page moves on;
   * coming back later shows "The session ended" instead.
   */
  interface Props {
    sessionId: string;
    /** A Claude session on this machine: Resume here can run it. */
    canResume: boolean;
  }

  let { sessionId, canResume }: Props = $props();

  /** The terminal that ended while it showed here. */
  let kept: string | undefined = $state();

  const view = $derived(sessionTerminal.state(sessionId, kept));
  const resuming = $derived(sessionTerminal.resuming === sessionId);
  const resumeError = $derived(sessionTerminal.error(sessionId));
  const focusState = $derived(liveControl.state(sessionId));

  function ended(id: string, whileShown: boolean) {
    sessionTerminal.markEnded(id);
    if (whileShown) kept = id;
  }

  function resume() {
    void sessionTerminal.resumeHere(sessionId);
  }
</script>

{#snippet resumeButton()}
  <Button
    surface="solid"
    tone="info"
    busy={resuming}
    busyLabel={m.live_resume_here_busy()}
    title={m.live_resume_here_title()}
    onclick={resume}
  >
    <CirclePlayIcon size="14" strokeWidth="2" aria-hidden="true" />
    {m.live_resume_here()}
  </Button>
{/snippet}

{#snippet resumeFailure()}
  {#if resumeError}
    <p class="session-terminal__error" role="alert">{resumeError}</p>
  {/if}
{/snippet}

{#if view.kind === "terminal"}
  {#if view.ended}
    <div class="session-terminal__ended-bar" role="status">
      <span>{m.live_terminal_ended_title()}</span>
      {#if canResume}
        {@render resumeButton()}
      {/if}
      {@render resumeFailure()}
    </div>
  {/if}
  {#key view.id}
    <TerminalPane id={view.id} onEnded={(whileShown) => ended(view.id, whileShown)} />
  {/key}
{:else if view.kind === "looking"}
  <EmptyState
    align="top"
    title={m.live_terminal_looking_title()}
    description={m.live_terminal_looking_description()}
  >
    {#snippet icon()}
      <Spinner size={24} label={m.live_terminal_looking_title()} />
    {/snippet}
  </EmptyState>
{:else if view.kind === "elsewhere"}
  {@const live = view.live}
  <EmptyState
    align="top"
    title={m.live_terminal_elsewhere_title()}
    description={m.live_terminal_elsewhere_description({ terminal: terminalLabel(live) })}
  >
    {#snippet icon()}
      <SquareTerminalIcon size="24" strokeWidth="1.75" />
    {/snippet}
    <Button
      busy={focusState.busy === "focus"}
      busyLabel={m.live_action_sending()}
      title={m.live_action_focus_title()}
      onclick={() => liveControl.run(live.id, "focus")}
    >
      <SquareTerminalIcon size="14" strokeWidth="2" aria-hidden="true" />
      {m.live_action_focus()}
    </Button>
    {#if focusState.error}
      <p class="session-terminal__error" role="alert">{focusState.error}</p>
    {/if}
  </EmptyState>
{:else}
  <EmptyState
    align="top"
    title={view.kind === "ended" ? m.live_terminal_ended_title() : m.live_terminal_not_running_title()}
    description={!canResume
      ? m.live_terminal_not_resumable_description()
      : view.kind === "ended"
        ? m.live_terminal_ended_description()
        : m.live_terminal_not_running_description()}
  >
    {#snippet icon()}
      <SquareTerminalIcon size="24" strokeWidth="1.75" />
    {/snippet}
    {#if canResume}
      {@render resumeButton()}
      {@render resumeFailure()}
    {/if}
  </EmptyState>
{/if}

<style>
  .session-terminal__ended-bar {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 8px 12px;
    padding: 6px 12px;
    font-size: 12.5px;
    color: var(--text-secondary);
    background: var(--bg-surface);
    border-bottom: 1px solid var(--border-muted);
  }

  .session-terminal__error {
    margin: 0;
    font-size: 12px;
    line-height: 1.4;
    color: var(--accent-red-ink);
    overflow-wrap: anywhere;
  }
</style>
