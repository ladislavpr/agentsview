<script lang="ts">
  import type { LiveSession } from "../../api/generated/index";
  import { m } from "../../i18n/index.js";
  import { FolderIcon, GitBranchIcon } from "../../icons.js";
  import LiveChangesChip from "./LiveChangesChip.svelte";
  import LiveFixButton from "./LiveFixButton.svelte";
  import LiveMergeButton from "./LiveMergeButton.svelte";
  import LivePrBadge from "./LivePrBadge.svelte";
  import {
    canTakePrompt,
    nextReasonId,
    changesAt,
    hiddenPrsLabel,
    hiddenPrsTip,
    looseChanges,
    splitPrs,
    workPlace,
  } from "./liveWork.js";

  /**
   * What a live session works on: its repository and branch (marked when
   * it is a linked worktree), the uncommitted changes there, its pull
   * requests, and the other repositories it changed. Renders nothing until
   * the server read the session's work.
   */
  interface Props {
    session: LiveSession;
    /** One line for a list row or the session header: no "also in" line. */
    compact?: boolean;
    /** A click on a changes chip asks the session to commit. Off in the
     * session header, which has no place for a failed request. */
    commitOnClick?: boolean;
    /** Each pull request's Fix and Merge buttons follow its badge (a
     * card; LiveNextActions with prsInline says why they are off). */
    prActions?: boolean;
  }

  let { session, compact = false, commitOnClick = true, prActions = false }: Props = $props();
  // The note LiveNextActions shows while the session cannot take a prompt.
  const reasonId = $derived(
    canTakePrompt(session) ? undefined : nextReasonId(session.id),
  );

  const work = $derived(session.work);
  const place = $derived(workPlace(session));
  const placeChanges = $derived(place ? changesAt(session, place.path) : undefined);
  // Folded merged or closed pull requests show once their chip is clicked.
  let showAll = $state(false);
  const split = $derived(splitPrs(work?.prs ?? []));
  const shownPrs = $derived(showAll ? [...split.shown, ...split.hidden] : split.shown);
  const hiddenPrs = $derived(showAll ? [] : split.hidden);
  const others = $derived(work?.repos ?? []);
  const loose = $derived(looseChanges(session));
</script>

{#if work && (place || shownPrs.length > 0 || hiddenPrs.length > 0 || others.length > 0)}
  <div class="live-work" class:live-work--compact={compact}>
    <div class="live-work__line">
      {#if place}
        <span class="live-work__chip" title={m.live_work_repo_title({ path: place.path })}>
          <FolderIcon size="12" strokeWidth="2" aria-hidden="true" />
          <span class="live-work__name">{place.repo}</span>
        </span>
        {#if place.branch}
          <span class="live-work__chip live-work__chip--branch">
            <GitBranchIcon size="12" strokeWidth="2" aria-hidden="true" />
            <span class="live-work__name">{place.branch}</span>
          </span>
        {/if}
        {#if place.worktreeOf}
          <span
            class="live-work__worktree"
            title={m.live_work_worktree_title({ repo: place.worktreeOf, path: place.path })}
            >{m.live_work_worktree()}</span
          >
        {/if}
        {#if placeChanges}
          <LiveChangesChip {session} changes={placeChanges} actionable={commitOnClick} />
        {/if}
      {/if}
      {#each loose as changes (changes.path)}
        <LiveChangesChip
          {session}
          {changes}
          tipPrefix={changes.path}
          actionable={commitOnClick}
        />
      {/each}
      {#each shownPrs as pr (pr.url)}
        <LivePrBadge {pr} />
        {#if prActions && (pr.fixes.length > 0 || pr.ready_to_merge)}
          <!-- Clicks on the actions act on the session, not on the card. -->
          <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
          <span class="live-work__pr-actions" onclick={(e) => e.stopPropagation()}>
            {#if pr.fixes.length > 0}
              <LiveFixButton {session} {pr} named={false} describedBy={reasonId} />
            {/if}
            {#if pr.ready_to_merge}
              <LiveMergeButton {session} {pr} named={false} describedBy={reasonId} />
            {/if}
          </span>
        {/if}
      {/each}
      {#if hiddenPrs.length > 0}
        <button
          type="button"
          class="live-work__more"
          title={hiddenPrsTip(hiddenPrs)}
          onclick={(e) => {
            e.stopPropagation();
            showAll = true;
          }}>{hiddenPrsLabel(hiddenPrs)}</button
        >
      {/if}
    </div>
    {#if !compact && others.length > 0}
      <div class="live-work__line live-work__also">
        <span class="live-work__also-label">{m.live_work_also_in()}</span>
        {#each others as repo (repo.path)}
          {@const changes = changesAt(session, repo.path)}
          <span class="live-work__chip" title={m.live_work_repo_title({ path: repo.path })}>
            <span class="live-work__name">{repo.name}</span>
            {#if repo.branch}
              <span class="live-work__sub">· {repo.branch}</span>
            {/if}
          </span>
          {#if changes}
            <LiveChangesChip
              {session}
              {changes}
              tipPrefix={repo.path}
              actionable={commitOnClick}
            />
          {/if}
        {/each}
      </div>
    {/if}
  </div>
{/if}

<style>
  .live-work {
    display: flex;
    flex-direction: column;
    gap: 6px;
    min-width: 0;
  }

  .live-work--compact {
    flex-shrink: 1;
  }

  .live-work__line {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 6px;
    min-width: 0;
  }

  .live-work--compact .live-work__line {
    flex-wrap: nowrap;
    overflow: hidden;
  }

  .live-work__chip {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    min-width: 0;
    max-width: 220px;
    min-height: 22px;
    padding: 1px 7px;
    border: 1px solid var(--border-muted);
    border-radius: var(--radius-md);
    background: var(--bg-inset);
    color: var(--text-secondary);
    font-size: 11px;
    line-height: 1;
    white-space: nowrap;
  }

  .live-work__chip--branch {
    font-family: var(--font-mono);
  }

  .live-work__name {
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .live-work__sub {
    color: var(--text-muted);
    font-family: var(--font-mono);
  }

  .live-work__worktree {
    padding: 2px 6px;
    border: 1px solid color-mix(in srgb, var(--accent-purple) 40%, transparent);
    border-radius: var(--radius-sm);
    background: color-mix(in srgb, var(--accent-purple) 10%, transparent);
    color: var(--accent-purple-ink);
    font-size: 10px;
    font-weight: 600;
    line-height: 14px;
    white-space: nowrap;
  }

  /* Part of the line: the fix list wraps onto a line of its own. */
  .live-work__pr-actions {
    display: contents;
  }

  .live-work__more {
    min-height: 22px;
    padding: 1px 7px;
    border: 1px solid var(--border-muted);
    border-radius: var(--radius-md);
    background: var(--bg-inset);
    color: var(--text-secondary);
    font: inherit;
    font-family: var(--font-mono);
    font-size: 11px;
    cursor: pointer;
  }

  .live-work__more:hover {
    color: var(--text-primary);
    border-color: var(--border-default);
  }

  .live-work__also {
    font-size: 11px;
  }

  .live-work__also-label {
    color: var(--text-muted);
  }
</style>
