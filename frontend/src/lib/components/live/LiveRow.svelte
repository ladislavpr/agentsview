<script lang="ts">
  import type { LiveSession } from "../../api/generated/index";
  import { m } from "../../i18n/index.js";
  import { GitBranchIcon } from "../../icons.js";
  import { router } from "../../stores/router.svelte.js";
  import { formatRelativeTime, formatTimestamp } from "../../utils/format.js";
  import LiveStatusBadge from "./LiveStatusBadge.svelte";
  import LiveToolChip from "./LiveToolChip.svelte";
  import { hasTranscript, sessionTitle, terminalLabel, waitingFor } from "./liveView.js";

  interface Props {
    session: LiveSession;
    /** The page clock; relative times refresh when it ticks. */
    now: number;
  }

  let { session, now }: Props = $props();

  const title = $derived(sessionTitle(session));
  const waiting = $derived(waitingFor(session));
  const pendingTool = $derived(
    waiting === "approval" ? session.preview.last_tools[0] : undefined,
  );
  const activity = $derived.by(() => {
    void now;
    return formatRelativeTime(session.last_activity);
  });

  function open(event: MouseEvent) {
    if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0)
      return;
    event.preventDefault();
    router.navigateToSession(session.id);
  }
</script>

{#snippet cells()}
  <span class="live-row__status">
    <LiveStatusBadge status={session.status} stale={session.stale} />
  </span>
  <span class="live-row__title">{title}</span>
  {#if session.stale}
    <span class="live-flag" title={m.live_stale_title()}>{m.live_stale()}</span>
  {/if}
  {#if session.orphaned}
    <span class="live-flag live-flag--orphaned" title={m.live_orphaned_title()}
      >{m.live_orphaned()}</span
    >
  {/if}
  {#if waiting}
    <span class="live-row__waiting" data-waiting={waiting}>
      {waiting === "approval" ? m.live_awaiting_approval() : m.live_awaiting_reply()}
      {#if pendingTool}
        <LiveToolChip tool={pendingTool} />
      {/if}
    </span>
  {/if}
  {#if session.branch}
    <span class="live-row__branch">
      <GitBranchIcon size="11" strokeWidth="2" aria-hidden="true" />
      {session.branch}
    </span>
  {/if}
  <span
    class="live-row__terminal"
    title={m.live_terminal_title({ terminal: terminalLabel(session) })}
  >
    {session.terminal.app_name}
  </span>
  <span
    class="live-row__time"
    title={session.last_activity
      ? m.live_last_activity_title({ time: formatTimestamp(session.last_activity, true) })
      : undefined}
  >
    {session.last_activity ? activity : ""}
  </span>
{/snippet}

{#if hasTranscript(session)}
  <a
    class="live-row"
    class:live-row--stale={session.stale}
    data-live-session={session.id}
    href={router.buildSessionHref(session.id)}
    onclick={open}
  >
    {@render cells()}
  </a>
{:else}
  <div
    class="live-row"
    class:live-row--stale={session.stale}
    data-live-session={session.id}
    title={m.live_no_transcript()}
  >
    {@render cells()}
  </div>
{/if}

<style>
  /* kit-ui-check-ignore: an in-app link row; Card's href variant reloads the page instead of routing. */
  .live-row {
    display: flex;
    align-items: center;
    gap: var(--space-5);
    min-height: 36px;
    min-width: 0;
    padding: 6px 12px;
    border: 1px solid var(--border-muted);
    border-radius: var(--radius-md);
    background: var(--bg-surface);
    color: inherit;
    text-decoration: none;
    font-size: 12px;
  }

  a.live-row:hover {
    border-color: var(--border-default);
  }

  .live-row--stale {
    border-style: dashed;
    background: var(--bg-primary);
  }

  .live-row__status {
    flex-shrink: 0;
    width: 104px;
  }

  .live-row__title {
    flex: 1 1 auto;
    min-width: 80px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-weight: 500;
    color: var(--text-primary);
  }

  .live-row__waiting {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
    max-width: 40%;
    padding: 2px 8px;
    border-radius: var(--radius-sm);
    background: color-mix(in srgb, var(--status-waiting) 12%, transparent);
    color: color-mix(in srgb, var(--status-waiting) 45%, var(--text-primary));
    font-weight: 600;
    white-space: nowrap;
    overflow: hidden;
  }

  .live-flag {
    flex-shrink: 0;
    padding: 2px 6px;
    border-radius: 999px;
    border: 1px solid var(--border-default);
    font-size: 10px;
    font-weight: 600;
    line-height: 14px;
    color: var(--text-secondary);
  }

  .live-flag--orphaned {
    border-color: color-mix(in srgb, var(--accent-orange) 50%, transparent);
    color: var(--accent-orange-ink);
  }

  .live-row__branch {
    display: inline-flex;
    align-items: center;
    gap: var(--space-2);
    max-width: 180px;
    flex-shrink: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-family: var(--font-mono);
    font-size: 11px;
    color: var(--text-muted);
  }

  .live-row__terminal {
    flex-shrink: 0;
    font-size: 11px;
    color: var(--text-muted);
  }

  .live-row__time {
    flex-shrink: 0;
    width: 64px;
    text-align: right;
    font-size: 11px;
    color: var(--text-muted);
    font-variant-numeric: tabular-nums;
  }
</style>
