<script lang="ts">
  import { IconButton } from "@kenn-io/kit-ui";
  import type { LiveSession } from "../../api/generated/index";
  import { m } from "../../i18n/index.js";
  import { GitBranchIcon, PencilIcon } from "../../icons.js";
  import { canReply, liveControl } from "../../stores/liveControl.svelte.js";
  import { liveNextActions } from "../../stores/liveNextActions.svelte.js";
  import { router } from "../../stores/router.svelte.js";
  import { formatRelativeTime, formatTimestamp } from "../../utils/format.js";
  import { liveMeta } from "../../stores/liveMeta.svelte.js";
  import LiveActions from "./LiveActions.svelte";
  import LiveMetaEditor from "./LiveMetaEditor.svelte";
  import LiveNextActions from "./LiveNextActions.svelte";
  import LiveSessionMenu from "./LiveSessionMenu.svelte";
  import LiveWorkChips from "./LiveWorkChips.svelte";
  import LiveReplyBox from "./LiveReplyBox.svelte";
  import LiveStatusBadge from "./LiveStatusBadge.svelte";
  import LiveToolChip from "./LiveToolChip.svelte";
  import {
    awaitingLabel,
    branchLabel,
    hasTranscript,
    terminalAppName,
    terminalLabel,
    waitingFor,
  } from "./liveView.js";
  import { prsToFix, workPlace } from "./liveWork.js";

  interface Props {
    session: LiveSession;
    /** The page clock; relative times refresh when it ticks. */
    now: number;
  }

  let { session, now }: Props = $props();

  const title = $derived(liveMeta.title(session));
  const editing = $derived(liveMeta.editing === session.id);
  const hasPlace = $derived(workPlace(session) !== null);
  // The row's second line offers the next steps the session's work has.
  const hasNext = $derived.by(() => {
    const work = session.work;
    if (!work) return false;
    return (
      work.unpushed.length > 0 ||
      prsToFix(work.prs).length > 0 ||
      work.prs.some((pr) => pr.ready_to_merge)
    );
  });
  const nextError = $derived(liveNextActions.state(session.id).error);
  const branch = $derived(branchLabel(session.branch));
  const waiting = $derived(waitingFor(session));
  const selected = $derived(liveControl.selectedId === session.id);
  const replyOpen = $derived((selected || waiting === "reply") && canReply(session));
  const actionError = $derived(liveControl.state(session.id).error);
  const errorId = $derived(`live-row-error-${session.id}`);
  const pendingTool = $derived(
    waiting === "approval" || waiting === "question" ? session.preview.last_tools[0] : undefined,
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
  <span class="live-row__heading">
    {#if hasTranscript(session)}
      <a
        class="live-row__title"
        href={router.buildSessionHref(session.id)}
        title={m.live_open_transcript({ title })}
        onclick={open}>{title}</a
      >
      <IconButton
        class="live-edit-title"
        size="sm"
        ariaLabel={m.live_edit_title()}
        onclick={() => (liveMeta.editing = session.id)}
      >
        <PencilIcon size="12" strokeWidth="2" aria-hidden="true" />
      </IconButton>
    {:else}
      <span class="live-row__title" title={m.live_no_transcript()}>{title}</span>
    {/if}
  </span>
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
      {awaitingLabel(waiting)}
      {#if pendingTool}
        <LiveToolChip tool={pendingTool} />
      {/if}
    </span>
  {/if}
  {#if hasPlace}
    <span class="live-row__work"><LiveWorkChips {session} compact /></span>
  {:else if branch}
    <span class="live-row__branch">
      <GitBranchIcon size="11" strokeWidth="2" aria-hidden="true" />
      {branch}
    </span>
  {/if}
  <span
    class="live-row__terminal"
    title={m.live_terminal_title({ terminal: terminalLabel(session) })}
  >
    {terminalAppName(session)}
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

<!-- A click selects the row; the title opens the transcript. -->
<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_noninteractive_element_interactions -->
<article
  class="live-row"
  class:live-row--stale={session.stale}
  class:live-row--selected={selected}
  class:live-row--question={waiting === "question"}
  data-live-session={session.id}
  aria-current={selected ? "true" : undefined}
  aria-label={title}
  onclick={() => liveControl.select(session.id)}
>
  <div class="live-row__line">
    {@render cells()}
    <LiveActions {session} showReply={false} compact />
    <LiveSessionMenu {session} />
  </div>
  {#if replyOpen || actionError || editing || hasNext || nextError}
    <div class="live-row__more">
      {#if editing}
        <LiveMetaEditor {session} />
      {/if}
      {#if hasNext || nextError}
        <LiveNextActions {session} />
      {/if}
      {#if replyOpen}
        <LiveReplyBox {session} describedBy={actionError ? errorId : undefined} />
      {/if}
      {#if actionError}
        <p id={errorId} class="live-row__error" role="alert">{actionError}</p>
      {/if}
    </div>
  {/if}
</article>

<style>
  /* kit-ui-check-ignore: a selectable row with its own actions; Card has no selection state. */
  .live-row {
    display: flex;
    flex-direction: column;
    gap: 6px;
    min-width: 0;
    padding: 4px 12px;
    border: 1px solid var(--border-muted);
    border-radius: var(--radius-md);
    background: var(--bg-surface);
    color: inherit;
    font-size: 12px;
  }

  .live-row:hover {
    border-color: var(--border-default);
  }

  /* A question waits on the user's pick, so it stands out: purple, not
     the selection's blue, and tinted so it still shows when selected. */
  .live-row--question {
    border-color: var(--accent-purple);
    box-shadow: 0 0 0 1px var(--accent-purple);
    background: color-mix(in srgb, var(--accent-purple) 6%, var(--bg-surface));
  }

  .live-row--question .live-row__waiting {
    background: color-mix(in srgb, var(--accent-purple) 12%, transparent);
    color: color-mix(in srgb, var(--accent-purple) 45%, var(--text-primary));
  }

  .live-row.live-row--selected {
    border-color: var(--accent-blue);
    box-shadow: 0 0 0 1px var(--accent-blue);
  }

  .live-row__line {
    display: flex;
    align-items: center;
    gap: var(--space-5);
    min-height: 28px;
    min-width: 0;
  }

  .live-row__more {
    display: flex;
    flex-direction: column;
    gap: 4px;
    padding-bottom: 4px;
  }

  .live-row__error {
    margin: 0;
    color: var(--accent-red-ink);
    overflow-wrap: anywhere;
  }

  .live-row--stale {
    border-style: dashed;
    background: var(--bg-primary);
  }

  .live-row__status {
    flex-shrink: 0;
    width: 104px;
  }

  .live-row__heading {
    display: inline-flex;
    align-items: center;
    gap: 2px;
    flex: 1 1 auto;
    min-width: 80px;
  }

  /* The pen shows while the title is hovered or the pen has focus. */
  .live-row__heading :global(.live-edit-title) {
    flex-shrink: 0;
    opacity: 0;
  }

  .live-row__heading:hover :global(.live-edit-title),
  .live-row__heading :global(.live-edit-title:focus-visible) {
    opacity: 1;
  }

  @media (hover: none) {
    .live-row__heading :global(.live-edit-title) {
      opacity: 1;
    }
  }

  .live-row__title {
    flex: 0 1 auto;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-weight: 500;
    color: var(--text-primary);
    text-decoration: none;
  }

  a.live-row__title:hover {
    text-decoration: underline;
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

  .live-row__work {
    display: inline-flex;
    flex: 0 1 auto;
    min-width: 0;
    max-width: 45%;
    overflow: hidden;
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
