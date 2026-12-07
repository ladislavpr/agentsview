<script lang="ts">
  import { IconButton } from "@kenn-io/kit-ui";
  import type { LiveSession } from "../../api/generated/index";
  import { m } from "../../i18n/index.js";
  import { ClockIcon, GitBranchIcon, PencilIcon, SquareTerminalIcon } from "../../icons.js";
  import { liveControl } from "../../stores/liveControl.svelte.js";
  import { router } from "../../stores/router.svelte.js";
  import { formatRelativeTime, formatTimestamp } from "../../utils/format.js";
  import { liveMeta } from "../../stores/liveMeta.svelte.js";
  import LiveActions from "./LiveActions.svelte";
  import LiveMetaEditor from "./LiveMetaEditor.svelte";
  import LiveNextActions from "./LiveNextActions.svelte";
  import LiveSessionMenu from "./LiveSessionMenu.svelte";
  import LiveSummary from "./LiveSummary.svelte";
  import LiveWorkChips from "./LiveWorkChips.svelte";
  import LiveStatusBadge from "./LiveStatusBadge.svelte";
  import LiveToolChip from "./LiveToolChip.svelte";
  import {
    awaitingLabel,
    branchLabel,
    hasTranscript,
    previewLine,
    terminalLabel,
    waitingFor,
  } from "./liveView.js";
  import { workPlace } from "./liveWork.js";

  interface Props {
    session: LiveSession;
    /** The page clock; relative times refresh when it ticks. */
    now: number;
    /** The number key that selects this card, when the hints show it. */
    shortcut?: number;
  }

  let { session, now, shortcut }: Props = $props();

  const selected = $derived(liveControl.selectedId === session.id);

  const title = $derived(liveMeta.title(session));
  const description = $derived(liveMeta.description(session));
  const editing = $derived(liveMeta.editing === session.id);
  const hasPlace = $derived(workPlace(session) !== null);
  const branch = $derived(branchLabel(session.branch));
  const line = $derived(previewLine(session.preview));
  const waiting = $derived(waitingFor(session));
  // A pending tool call the user must answer: allow it, or answer its question.
  const asking = $derived(waiting === "approval" || waiting === "question");
  const tools = $derived(session.preview.last_tools);
  // Older tool calls say nothing about what an idle session does now.
  const showTools = $derived(
    tools.length > 0 && (session.status === "working" || asking),
  );
  const activity = $derived.by(() => {
    void now;
    return formatRelativeTime(session.last_activity);
  });
  const titleId = $derived(`live-card-title-${session.id}`);

  function open(event: MouseEvent) {
    if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0)
      return;
    event.preventDefault();
    router.navigateToSession(session.id);
  }
</script>

{#snippet body()}
  <div class="live-card__top">
    {#if shortcut !== undefined}
      <span class="live-card__key" aria-hidden="true">{shortcut}</span>
    {/if}
    <LiveStatusBadge status={session.status} stale={session.stale} />
    {#if session.stale}
      <span class="live-flag" title={m.live_stale_title()}>{m.live_stale()}</span>
    {/if}
    {#if session.orphaned}
      <span class="live-flag live-flag--orphaned" title={m.live_orphaned_title()}
        >{m.live_orphaned()}</span
      >
    {/if}
    {#if session.last_activity}
      <span
        class="live-card__time"
        title={m.live_last_activity_title({ time: formatTimestamp(session.last_activity, true) })}
      >
        <ClockIcon size="11" strokeWidth="2" aria-hidden="true" />
        {activity}
      </span>
    {/if}
    <span class="live-card__menu" class:live-card__menu--end={!session.last_activity}>
      <LiveSessionMenu {session} />
    </span>
  </div>

  {#if editing}
    <LiveMetaEditor {session} />
  {/if}
  <div class="live-card__heading" hidden={editing}>
    <h3 class="live-card__title" id={titleId}>
      {#if hasTranscript(session)}
        <a
          class="live-card__link"
          href={router.buildSessionHref(session.id)}
          title={m.live_open_transcript({ title })}
          onclick={open}>{title}</a
        >
      {:else}
        <span title={m.live_no_transcript()}>{title}</span>
      {/if}
    </h3>
    {#if hasTranscript(session)}
      <IconButton
        class="live-edit-title"
        size="sm"
        ariaLabel={m.live_edit_title()}
        onclick={() => (liveMeta.editing = session.id)}
      >
        <PencilIcon size="12" strokeWidth="2" aria-hidden="true" />
      </IconButton>
    {/if}
  </div>
  {#if description && !editing}
    <p class="live-card__description">{description}</p>
  {/if}

  {#if !hasPlace}
    <div class="live-card__meta">
      <span class="live-card__project">{session.project}</span>
      {#if branch}
        <span class="live-card__branch">
          <GitBranchIcon size="11" strokeWidth="2" aria-hidden="true" />
          {branch}
        </span>
      {/if}
    </div>
  {/if}
  <LiveWorkChips {session} prActions />

  {#if waiting}
    <div class="live-card__waiting" data-waiting={waiting}>
      <strong>
        {awaitingLabel(waiting)}
      </strong>
      {#if asking}
        {#each tools as tool, i (i)}
          <LiveToolChip {tool} />
        {/each}
      {/if}
    </div>
  {/if}

  {#if line}
    <p class="live-card__preview" data-role={line.role}>
      <span class="live-card__role">
        {line.role === "assistant" ? m.live_preview_assistant() : m.live_preview_user()}
      </span>
      {line.text}
    </p>
  {:else if session.preview.message_count === 0}
    <p class="live-card__preview live-card__preview--empty">{m.live_preview_empty()}</p>
  {/if}

  <LiveSummary {session} {now} />

  {#if showTools && !asking}
    <div class="live-card__tools">
      {#each tools as tool, i (i)}
        <LiveToolChip {tool} />
      {/each}
    </div>
  {/if}

  <div class="live-card__terminal" title={m.live_terminal_title({ terminal: terminalLabel(session) })}>
    <SquareTerminalIcon size="11" strokeWidth="2" aria-hidden="true" />
    {terminalLabel(session)}
  </div>
{/snippet}

<!-- A click selects the card (the keyboard selects with 1–9 and the
     arrows); the title opens the transcript, the actions act on the
     terminal. -->
<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_noninteractive_element_interactions -->
<article
  class="live-card live-card--{session.status}"
  class:live-card--stale={session.stale}
  class:live-card--selected={selected}
  class:live-card--question={waiting === "question"}
  data-live-session={session.id}
  aria-current={selected ? "true" : undefined}
  aria-labelledby={titleId}
  onclick={() => liveControl.select(session.id)}
>
  <div class="live-card__body">
    {@render body()}
    <LiveNextActions {session} prsInline />
    <LiveActions {session} showReply={selected || waiting === "reply"} />
  </div>
</article>

<style>
  .live-card {
    display: block;
    min-width: 0;
    padding: 14px 16px;
    border: 1px solid var(--border-muted);
    border-radius: var(--radius-lg);
    background: var(--bg-surface);
    color: inherit;
    text-decoration: none;
    transition: border-color 0.15s;
  }

  .live-card:hover {
    border-color: var(--border-default);
  }

  /* The selection outranks the status edge; the status badge still says it. */
  .live-card.live-card--selected {
    border-color: var(--accent-blue);
    box-shadow: 0 0 0 1px var(--accent-blue);
  }

  .live-card__link {
    color: inherit;
    text-decoration: none;
  }

  .live-card__link:hover {
    text-decoration: underline;
  }

  .live-card__key {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    min-width: 16px;
    height: 16px;
    padding: 0 3px;
    border: 1px solid var(--border-default);
    border-radius: var(--radius-sm);
    font-family: var(--font-mono);
    font-size: 10px;
    font-weight: 600;
    color: var(--text-secondary);
  }

  /* The edge carries the status at rest; the badge says which. */
  .live-card--working {
    border-color: color-mix(in srgb, var(--accent-green) 40%, var(--border-muted));
  }

  .live-card--waiting {
    border-color: color-mix(in srgb, var(--status-waiting) 55%, var(--border-muted));
  }

  /* A question waits on the user's pick, so it stands out: purple, not
     the selection's blue, and tinted so it still shows when selected. */
  .live-card--question {
    border-color: var(--accent-purple);
    box-shadow: 0 0 0 1px var(--accent-purple);
    background: color-mix(in srgb, var(--accent-purple) 6%, var(--bg-surface));
  }

  .live-card--question .live-card__waiting {
    border-left-color: var(--accent-purple);
    background: color-mix(in srgb, var(--accent-purple) 12%, transparent);
    color: color-mix(in srgb, var(--accent-purple) 45%, var(--text-primary));
  }

  .live-card--errored {
    border-color: color-mix(in srgb, var(--accent-red) 40%, var(--border-muted));
  }

  /* Stale cards step back with a dashed edge rather than lower opacity,
     which would take their text below AA contrast. */
  .live-card--stale {
    border-style: dashed;
    border-color: var(--border-default);
    background: var(--bg-primary);
  }

  .live-card__body {
    display: flex;
    flex-direction: column;
    gap: 8px;
    min-width: 0;
  }

  .live-card__top {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 6px;
  }

  .live-flag {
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

  .live-card__menu {
    display: inline-flex;
  }

  .live-card__menu--end {
    margin-left: auto;
  }

  .live-card__description {
    margin: 0;
    font-size: 12px;
    line-height: 1.45;
    color: var(--text-secondary);
    overflow-wrap: anywhere;
  }

  .live-card__time {
    margin-left: auto;
    display: inline-flex;
    align-items: center;
    gap: 4px;
    font-size: 11px;
    color: var(--text-muted);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }

  .live-card__heading {
    display: flex;
    align-items: flex-start;
    gap: 2px;
    min-width: 0;
  }

  /* display: flex would show it while edited. */
  .live-card__heading[hidden] {
    display: none;
  }

  /* The pen shows while the title is hovered or the pen has focus. */
  .live-card__heading :global(.live-edit-title) {
    flex-shrink: 0;
    margin-top: -2px;
    opacity: 0;
  }

  .live-card__heading:hover :global(.live-edit-title),
  .live-card__heading :global(.live-edit-title:focus-visible) {
    opacity: 1;
  }

  @media (hover: none) {
    .live-card__heading :global(.live-edit-title) {
      opacity: 1;
    }
  }

  .live-card__title {
    min-width: 0;
    margin: 0;
    font-size: 14px;
    font-weight: 600;
    line-height: 1.35;
    color: var(--text-primary);
    display: -webkit-box;
    -webkit-line-clamp: 2;
    line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
    overflow-wrap: anywhere;
  }

  .live-card__meta,
  .live-card__terminal {
    display: flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
    font-family: var(--font-mono);
    font-size: 11px;
    color: var(--text-muted);
  }

  .live-card__terminal {
    gap: 4px;
    font-family: var(--font-sans);
  }

  .live-card__project {
    color: var(--text-secondary);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .live-card__branch {
    display: inline-flex;
    align-items: center;
    gap: var(--space-2);
    min-width: 0;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .live-card__waiting {
    display: flex;
    flex-direction: column;
    gap: 6px;
    padding: 8px 10px;
    border-left: 3px solid var(--status-waiting);
    border-radius: var(--radius-sm);
    border-start-start-radius: 0;
    border-end-start-radius: 0;
    background: color-mix(in srgb, var(--status-waiting) 12%, transparent);
    font-size: 12px;
    color: color-mix(in srgb, var(--status-waiting) 45%, var(--text-primary));
  }

  .live-card__preview {
    margin: 0;
    font-size: 12px;
    line-height: 1.5;
    color: var(--text-secondary);
    display: -webkit-box;
    -webkit-line-clamp: 3;
    line-clamp: 3;
    -webkit-box-orient: vertical;
    overflow: hidden;
    overflow-wrap: anywhere;
  }

  .live-card__preview--empty {
    font-style: italic;
    color: var(--text-muted);
  }

  .live-card__role {
    font-weight: 600;
    color: var(--text-primary);
    margin-right: 4px;
  }

  .live-card__tools {
    display: flex;
    flex-direction: column;
    gap: 4px;
    min-width: 0;
  }
</style>
