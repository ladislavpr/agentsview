<script lang="ts">
  import { StatusDot } from "@kenn-io/kit-ui";
  import { m } from "../../i18n/index.js";
  import { liveSessions } from "../../stores/live.svelte.js";
  import { LIVE_SESSION_STATUS } from "../../stores/sessionStatus.svelte.js";
  import { liveStatusLabel } from "../live/liveView.js";
  import type { PaletteLiveAction } from "./paletteLive.js";

  /**
   * Agent Session Control: a result's Focus (running) or Resume cell, a
   * virtual-focus target of the palette input like the copy-ID cell.
   */
  interface Props {
    id: string;
    sessionId: string;
    action: PaletteLiveAction;
    active: boolean;
    onrun: () => void;
    onhover: () => void;
  }

  let { id, sessionId, action, active, onrun, onhover }: Props = $props();

  const live = $derived(liveSessions.byId.get(sessionId));
</script>

<button
  type="button"
  role="gridcell"
  {id}
  tabindex="-1"
  class="item-live"
  class:active
  aria-selected={active}
  aria-label={action === "focus" ? m.live_action_focus() : m.palette_live_resume()}
  title={action === "focus" ? m.palette_live_focus_title() : m.palette_live_resume_title()}
  onmousedown={(e) => e.preventDefault()}
  onclick={onrun}
  onmouseenter={onhover}
>
  {#if action === "focus" && live}
    <StatusDot
      status={LIVE_SESSION_STATUS[live.status]}
      label={liveStatusLabel(live.status)}
      size={7}
      animated={!live.stale && live.status === "working"}
    />
  {/if}
  {action === "focus" ? m.palette_live_focus() : m.palette_live_resume()}
</button>

<style>
  /* Laid over the gutter the result reserves for it, left of the copy-ID
     cell, as that cell is. */
  .item-live {
    position: absolute;
    top: 6px;
    right: var(--palette-live-right);
    display: inline-flex;
    align-items: center;
    gap: 4px;
    max-width: var(--palette-live-width);
    padding: 1px 6px;
    border: 1px solid var(--border-default);
    border-radius: var(--radius-sm);
    font-size: 12px;
    color: var(--text-secondary);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
    cursor: pointer;
  }

  .item-live:hover,
  .item-live.active {
    background: var(--bg-inset);
    color: var(--text-primary);
  }
</style>
