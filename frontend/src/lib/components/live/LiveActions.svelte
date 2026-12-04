<script lang="ts">
  import { Button, IconButton } from "@kenn-io/kit-ui";
  import type { LiveSession } from "../../api/generated/index";
  import { m } from "../../i18n/index.js";
  import { CheckIcon, SquareTerminalIcon, XIcon } from "../../icons.js";
  import {
    canApprove,
    canReply,
    liveControl,
    type LiveAction,
  } from "../../stores/liveControl.svelte.js";
  import LiveReplyBox from "./LiveReplyBox.svelte";
  import { waitingFor } from "./liveView.js";

  interface Props {
    session: LiveSession;
    /** Offers the reply box (selected card, or a session waiting for a
     * reply) when the session can take one. */
    showReply: boolean;
    /** One line for a list row: the buttons only, Focus as an icon. The
     * row shows the reply box and the failure on its own second line. */
    compact?: boolean;
  }

  let { session, showReply, compact = false }: Props = $props();

  const actionState = $derived(liveControl.state(session.id));
  const approvable = $derived(canApprove(session));
  // A question is answered in the terminal: Focus becomes the one action,
  // and stands out so a session asking something is easy to spot.
  const question = $derived(waitingFor(session) === "question");
  const errorId = $derived(`live-action-error-${session.id}`);

  function label(action: LiveAction, idle: string): string {
    return actionState.done === action ? m.live_action_sent() : idle;
  }
</script>

{#snippet buttons()}
  {#if approvable}
    <Button
      size="sm"
      tone="success"
      surface="solid"
      busy={actionState.busy === "approve"}
      busyLabel={m.live_action_sending()}
      disabled={actionState.busy !== null}
      title={m.live_action_approve_title()}
      onclick={() => liveControl.run(session.id, "approve")}
    >
      <CheckIcon size="14" strokeWidth="2" aria-hidden="true" />
      {label("approve", m.live_action_approve())}
    </Button>
    <Button
      size="sm"
      tone="danger"
      busy={actionState.busy === "reject"}
      busyLabel={m.live_action_sending()}
      disabled={actionState.busy !== null}
      title={m.live_action_reject_title()}
      onclick={() => liveControl.run(session.id, "reject")}
    >
      <XIcon size="14" strokeWidth="2" aria-hidden="true" />
      {label("reject", m.live_action_reject())}
    </Button>
  {/if}
  {#if question}
    <Button
      size="sm"
      tone="workflow"
      surface="solid"
      busy={actionState.busy === "focus"}
      busyLabel={m.live_action_sending()}
      disabled={actionState.busy !== null}
      title={m.live_action_focus_title()}
      onclick={() => liveControl.run(session.id, "focus")}
    >
      <SquareTerminalIcon size="14" strokeWidth="2" aria-hidden="true" />
      {label("focus", compact ? m.live_action_answer_short() : m.live_action_answer())}
    </Button>
  {:else if compact}
    <IconButton
      size="sm"
      ariaLabel={label("focus", m.live_action_focus())}
      title={m.live_action_focus_title()}
      disabled={actionState.busy !== null}
      onclick={() => liveControl.run(session.id, "focus")}
    >
      <SquareTerminalIcon size="14" strokeWidth="2" aria-hidden="true" />
    </IconButton>
  {:else}
    <Button
      size="sm"
      busy={actionState.busy === "focus"}
      busyLabel={m.live_action_sending()}
      disabled={actionState.busy !== null}
      title={m.live_action_focus_title()}
      onclick={() => liveControl.run(session.id, "focus")}
    >
      <SquareTerminalIcon size="14" strokeWidth="2" aria-hidden="true" />
      {label("focus", m.live_action_focus())}
    </Button>
  {/if}
{/snippet}

<!-- Clicks on the actions act on the session and leave the selection as
     it is: selecting would raise this terminal over the one just focused. -->
<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
<div
  class="live-actions"
  class:live-actions--compact={compact}
  onclick={(e) => e.stopPropagation()}
>
  {#if compact}
    {@render buttons()}
  {:else}
    <div class="live-actions__buttons">{@render buttons()}</div>
    {#if showReply && canReply(session)}
      <LiveReplyBox {session} describedBy={actionState.error ? errorId : undefined} />
    {/if}
    {#if actionState.error}
      <p id={errorId} class="live-actions__error" role="alert">{actionState.error}</p>
    {/if}
  {/if}
</div>

<style>
  .live-actions {
    display: flex;
    flex-direction: column;
    gap: 6px;
    min-width: 0;
  }

  .live-actions--compact {
    flex-direction: row;
    align-items: center;
    flex-shrink: 0;
  }

  .live-actions__buttons {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 6px;
  }

  .live-actions__error {
    margin: 0;
    font-size: 12px;
    line-height: 1.4;
    color: var(--accent-red-ink);
    overflow-wrap: anywhere;
  }
</style>
