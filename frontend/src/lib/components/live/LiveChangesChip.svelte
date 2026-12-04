<script lang="ts">
  import { Tooltip } from "@kenn-io/kit-ui";
  import type { LiveSession, LiveworkRepoChanges } from "../../api/generated/index";
  import { m } from "../../i18n/index.js";
  import { actionKey, liveNextActions } from "../../stores/liveNextActions.svelte.js";
  import { formatCount } from "../../utils/format.js";
  import { GitCommitIcon } from "./liveIcons.js";
  import { canTakePrompt, changedFileCount, changesTip, type CommitHint } from "./liveWork.js";

  /**
   * A repo's uncommitted changes. When the session edited some of them, a
   * click asks it to commit them, while it is idle; the tooltip lists its
   * files and counts the others.
   */
  interface Props {
    session: LiveSession;
    changes: LiveworkRepoChanges;
    /** Text before the tip, such as the repo's path. */
    tipPrefix?: string;
    /** Offer the commit on click. Off where a failed request could not be
     * shown (the session header): the chip then only shows the changes. */
    actionable?: boolean;
  }

  let { session, changes, tipPrefix, actionable = true }: Props = $props();

  const canSend = $derived(canTakePrompt(session));
  const hint = $derived<CommitHint>(!actionable ? "none" : canSend ? "click" : "idle");
  const own = $derived(changes.own_files.length > 0);
  const actionState = $derived(liveNextActions.state(session.id));
  const key = $derived(actionKey("commit", changes.path));
  const sent = $derived(actionable && actionState.done === key);
  const busy = $derived(actionState.busy === key);
  const tip = $derived(
    [tipPrefix, sent ? m.live_work_commit_sent() : changesTip(changes, hint)]
      .filter(Boolean)
      .join(" · "),
  );
  const label = $derived(
    m.live_work_changes_chip({ countLabel: formatCount(changedFileCount(changes)) }),
  );
  const visible = $derived(sent ? m.live_action_sent() : label);

  function commit(event: MouseEvent) {
    // The chip sits on the card: the click must not also select it.
    event.stopPropagation();
    void liveNextActions.send(session.id, "commit", changes.path);
  }
</script>

<Tooltip text={tip} focusable={!(actionable && own && canSend)}>
  {#if actionable && own && canSend}
    <button
      type="button"
      class="live-changes live-changes--own live-changes--action"
      aria-label={`${visible}. ${tip}`}
      aria-busy={busy}
      disabled={busy}
      onclick={commit}
    >
      <GitCommitIcon size="12" strokeWidth="2" aria-hidden="true" />
      {visible}
    </button>
  {:else}
    <span class="live-changes" class:live-changes--own={own} aria-label={`${label}. ${tip}`}>
      <GitCommitIcon size="12" strokeWidth="2" aria-hidden="true" />
      {label}
    </span>
  {/if}
</Tooltip>

<style>
  .live-changes {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    min-height: 22px;
    padding: 1px 7px;
    border: 1px solid var(--border-muted);
    border-radius: var(--radius-md);
    background: var(--bg-inset);
    color: var(--text-secondary);
    font: inherit;
    font-size: 11px;
    line-height: 1;
    white-space: nowrap;
  }

  .live-changes--own {
    border-color: color-mix(in srgb, var(--accent-amber) 45%, var(--border-muted));
    background: color-mix(in srgb, var(--accent-amber) 10%, transparent);
    color: var(--accent-amber-ink);
  }

  .live-changes--action {
    cursor: pointer;
  }

  .live-changes--action:hover:not(:disabled) {
    border-color: var(--accent-amber);
  }

  .live-changes--action:focus-visible {
    outline: 2px solid var(--accent-blue);
    outline-offset: 1px;
  }
</style>
