<script lang="ts">
  import type { LiveworkSessionPR } from "../../api/generated/index";
  import { m } from "../../i18n/index.js";
  import { CheckIcon, CircleCheckIcon, PencilIcon, ClockIcon, XIcon } from "../../icons.js";
  import {
    ArrowDownToLineIcon,
    CircleDashedIcon,
    GitMergeIcon,
    GitPullRequestClosedIcon,
    LoaderCircleIcon,
    MessageCircleIcon,
  } from "./liveIcons.js";
  import { prBadgeState, prTip } from "./liveWork.js";

  /** A pull request of a live session: its state at a glance, linking to
   * it. The tooltip and the link's name say the state in words. */
  interface Props {
    pr: LiveworkSessionPR;
  }

  let { pr }: Props = $props();

  const badge = $derived(pr.status ? prBadgeState(pr.status) : null);
  const tip = $derived(prTip(pr.status));
</script>

<a
  class="live-pr live-pr--{badge?.tone ?? 'neutral'}"
  class:live-pr--stale={badge?.stale}
  class:live-pr--draft={badge?.draft}
  href={pr.url}
  target="_blank"
  rel="noopener noreferrer"
  title={`${pr.label} · ${tip}`}
  data-tone={badge?.tone ?? "unknown"}
  onclick={(e) => e.stopPropagation()}
>
  <span class="live-pr__label">{pr.label}</span>
  <span class="kit-sr-only">{tip}</span>
  {#if badge}
    <span class="live-pr__items" aria-hidden="true">
      {#if badge.tone === "merged"}
        <span class="live-pr__item live-pr__item--merged">
          <GitMergeIcon size="12" strokeWidth="2" />{m.live_pr_merged()}
        </span>
      {:else if badge.tone === "closed"}
        <span class="live-pr__item live-pr__item--closed">
          <GitPullRequestClosedIcon size="12" strokeWidth="2" />{m.live_pr_closed()}
        </span>
      {:else}
        {#if badge.draft}
          <span class="live-pr__item">
            <CircleDashedIcon size="12" strokeWidth="2" />{m.live_pr_draft()}
          </span>
        {/if}
        {#if badge.queue}
          <span class="live-pr__item live-pr__item--info">
            <ClockIcon size="12" strokeWidth="2" />
            {badge.queue === "queued" ? m.live_pr_queued() : m.live_pr_auto_merge()}
          </span>
        {/if}
        {#if badge.checks}
          <span class="live-pr__item live-pr__item--{badge.checks.state}">
            {#if badge.checks.state === "passing"}
              <CheckIcon size="12" strokeWidth="2.5" />
            {:else if badge.checks.state === "failing"}
              <XIcon size="12" strokeWidth="2.5" />
            {:else}
              <LoaderCircleIcon size="12" strokeWidth="2.5" />
            {/if}
            <span class="live-pr__num">{badge.checks.passing}/{badge.checks.total}</span>
          </span>
        {/if}
        {#if badge.unresolved > 0}
          <span class="live-pr__item live-pr__item--pending">
            <MessageCircleIcon size="12" strokeWidth="2" />
            <span class="live-pr__num">{badge.unresolved}</span>
          </span>
        {/if}
        {#if badge.review === "approved"}
          <span class="live-pr__item live-pr__item--passing">
            <CircleCheckIcon size="12" strokeWidth="2" />
          </span>
        {:else if badge.review === "changes_requested"}
          <span class="live-pr__item live-pr__item--failing">
            <PencilIcon size="12" strokeWidth="2" />
          </span>
        {/if}
        {#if badge.behind}
          <span class="live-pr__item live-pr__item--pending">
            <ArrowDownToLineIcon size="12" strokeWidth="2" />
          </span>
        {/if}
        {#if badge.conflicts}
          <span class="live-pr__item live-pr__item--failing live-pr__conflict">!</span>
        {/if}
      {/if}
    </span>
  {/if}
</a>

<style>
  .live-pr {
    --pr-tone: var(--text-muted);
    display: inline-flex;
    align-items: center;
    gap: 6px;
    min-height: 22px;
    padding: 1px 7px;
    border: 1px solid color-mix(in srgb, var(--pr-tone) 35%, var(--border-muted));
    border-radius: var(--radius-md);
    background: color-mix(in srgb, var(--pr-tone) 8%, transparent);
    color: var(--text-secondary);
    font-size: 11px;
    line-height: 1;
    text-decoration: none;
    white-space: nowrap;
  }

  .live-pr:hover {
    border-color: color-mix(in srgb, var(--pr-tone) 60%, var(--border-default));
  }

  .live-pr--merged {
    --pr-tone: var(--accent-purple);
  }

  .live-pr--closed,
  .live-pr--failing {
    --pr-tone: var(--accent-red);
  }

  .live-pr--pending,
  .live-pr--attention {
    --pr-tone: var(--accent-amber);
  }

  .live-pr--passing {
    --pr-tone: var(--accent-green);
  }

  .live-pr--draft {
    border-style: dashed;
  }

  /* An out-of-date status steps back with a dotted edge and muted ink;
     lower opacity would take the text below AA contrast. */
  .live-pr--stale {
    border-style: dotted;
    background: transparent;
  }

  .live-pr__label {
    font-family: var(--font-mono);
    color: var(--text-primary);
  }

  .live-pr__items {
    display: inline-flex;
    align-items: center;
    gap: 6px;
  }

  .live-pr__item {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    font-weight: 600;
  }

  .live-pr__num {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
  }

  .live-pr__item--merged {
    color: var(--accent-purple-ink);
  }

  .live-pr__item--closed,
  .live-pr__item--failing {
    color: var(--accent-red-ink);
  }

  .live-pr__item--pending {
    color: var(--accent-amber-ink);
  }

  .live-pr__item--passing {
    color: var(--accent-green-ink);
  }

  .live-pr__item--info {
    color: var(--accent-blue-ink);
  }

  .live-pr__conflict {
    font-weight: 700;
  }
</style>
