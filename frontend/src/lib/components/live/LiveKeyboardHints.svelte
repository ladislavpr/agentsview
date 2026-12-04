<script lang="ts">
  import { IconButton, KbdBadge } from "@kenn-io/kit-ui";
  import type { LiveSession } from "../../api/generated/index";
  import { m } from "../../i18n/index.js";
  import { XIcon } from "../../icons.js";
  import { canApprove, canReply } from "../../stores/liveControl.svelte.js";

  interface Props {
    /** The selected session; its actions join the hints. */
    selected: LiveSession | null;
    staleCount: number;
    hideStale: boolean;
    onDismiss: () => void;
  }

  let { selected, staleCount, hideStale, onDismiss }: Props = $props();
</script>

{#snippet hint(keys: string[], label: string)}
  <span class="live-hint">
    <KbdBadge {keys} joiner="plus" />
    <span>{label}</span>
  </span>
{/snippet}

<div class="live-hints" role="note" aria-label={m.live_hints_label()}>
  <div class="live-hints__list">
    {@render hint(["1–9"], m.live_hint_select())}
    {@render hint(["↑", "↓"], m.live_hint_move())}
    {#if staleCount > 0}
      {@render hint(["S"], hideStale ? m.live_hint_show_stale() : m.live_hint_hide_stale())}
    {/if}
    {@render hint(["Ctrl", "1"], m.live_hint_grid())}
    {@render hint(["Ctrl", "2"], m.live_hint_list())}
    {@render hint(["N"], m.live_hint_new())}
    {#if selected}
      <span class="live-hints__divider" aria-hidden="true"></span>
      {@render hint(["Enter"], m.live_hint_focus())}
      {#if canApprove(selected)}
        {@render hint(["A"], m.live_hint_approve())}
        {@render hint(["X"], m.live_hint_reject())}
      {/if}
      {#if canReply(selected)}
        {@render hint(["R"], m.live_hint_reply())}
      {/if}
      {@render hint(["Esc"], m.live_hint_clear())}
    {/if}
  </div>
  <IconButton size="sm" ariaLabel={m.live_hints_hide()} onclick={onDismiss}>
    <XIcon size="14" strokeWidth="2" aria-hidden="true" />
  </IconButton>
</div>

<style>
  .live-hints {
    position: sticky;
    bottom: 12px;
    z-index: 2;
    display: flex;
    align-items: center;
    gap: 8px;
    margin-top: 16px;
    padding: 6px 8px 6px 14px;
    border: 1px solid var(--border-default);
    border-radius: var(--radius-lg);
    background: var(--bg-surface);
    box-shadow: var(--shadow-md, 0 4px 12px rgb(0 0 0 / 0.12));
  }

  .live-hints__list {
    display: flex;
    align-items: center;
    justify-content: center;
    flex-wrap: wrap;
    flex: 1;
    gap: 6px 16px;
    min-width: 0;
  }

  .live-hint {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    font-size: 12px;
    color: var(--text-secondary);
    white-space: nowrap;
  }

  .live-hints__divider {
    width: 1px;
    height: 12px;
    background: var(--border-muted);
  }
</style>
