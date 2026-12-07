<script lang="ts">
  import {
    Button,
    EmptyState,
    FilterDropdown,
    IconButton,
    SearchInput,
    SegmentedControl,
    StatusDot,
    Toggle,
    showFlash,
  } from "@kenn-io/kit-ui";
  import { onMount } from "svelte";
  import { ApiError } from "../../api/runtime.js";
  import { m } from "../../i18n/index.js";
  import {
    ActivityIcon,
    ChevronDownIcon,
    LayoutGridIcon,
    LayoutListIcon,
    PlusIcon,
    SparklesIcon,
  } from "../../icons.js";
  import { liveSessions } from "../../stores/live.svelte.js";
  import { liveControl } from "../../stores/liveControl.svelte.js";
  import { liveFilters } from "../../stores/liveFilters.svelte.js";
  import { createError, liveLifecycle, startedNotice } from "../../stores/liveLifecycle.svelte.js";
  import { liveMeta } from "../../stores/liveMeta.svelte.js";
  import { livePrefs } from "../../stores/livePrefs.svelte.js";
  import { liveServerSettings } from "../../stores/liveServerSettings.svelte.js";
  import { liveSummaries } from "../../stores/liveSummaries.svelte.js";
  import { ui } from "../../stores/ui.svelte.js";
  import LiveKeyboardHints from "./LiveKeyboardHints.svelte";
  import LiveNewSessionDialog from "./LiveNewSessionDialog.svelte";
  import { registerLiveShortcuts } from "./liveShortcuts.js";
  import { LIVE_SESSION_STATUS } from "../../stores/sessionStatus.svelte.js";
  import { formatCount } from "../../utils/format.js";
  import LibraryPageHeader from "../shared/LibraryPageHeader.svelte";
  import LoadError from "../shared/LoadError.svelte";
  import LoadingState from "../shared/LoadingState.svelte";
  import LiveCard from "./LiveCard.svelte";
  import LiveRow from "./LiveRow.svelte";
  import { matchesLiveFilter, projectOptions, terminalOptions } from "./liveFilter.js";
  import {
    countByStatus,
    groupLiveSessions,
    hasTranscript,
    LIVE_STATUSES,
    liveStatusCountLabel,
    loadHideStale,
    loadViewMode,
    saveHideStale,
    saveViewMode,
    sessionOrder,
    type LiveGroup,
    type LiveViewMode,
  } from "./liveView.js";

  let viewMode: LiveViewMode = $state(loadViewMode());
  let hideStale = $state(loadHideStale());
  // Relative times ("5m ago") refresh on this clock.
  let now = $state(Date.now());
  let newSessionOpen = $state(false);
  /** The dialog opens with its Advanced options shown. */
  let newSessionAdvanced = $state(false);
  let quickStarting = $state(false);
  /** The default folder a quick start just failed in. */
  let newSessionFailedFolder = $state("");

  function openNewSession(advanced: boolean, failedFolder = "") {
    newSessionAdvanced = advanced;
    newSessionFailedFolder = failedFolder;
    newSessionOpen = true;
  }

  /** New session: starts in the default folder right away when the
   * settings say not to ask, else asks for the folder. A start that fails
   * says why and asks. */
  async function newSession() {
    if (liveSessions.unavailable || quickStarting) return;
    // Taken before the settings load: a second press meanwhile would
    // start a second session.
    quickStarting = true;
    try {
      const settings = await liveServerSettings.load();
      if (!settings || settings.ask_for_folder || !settings.default_folder) {
        openNewSession(false);
        return;
      }
      try {
        const created = await liveLifecycle.create({
          folder: settings.default_folder,
          terminal: settings.default_terminal,
        });
        showFlash(startedNotice(created), { tone: "success" });
      } catch (err) {
        showFlash(createError(err), { tone: "danger" });
        // A 400 is the folder's fault: don't offer it again. A start that
        // failed for another reason (the terminal, the server) may work
        // in it on a second try.
        const folderFailed = err instanceof ApiError && err.status === 400;
        openNewSession(false, folderFailed ? settings.default_folder : "");
      }
    } finally {
      quickStarting = false;
    }
  }

  onMount(() => {
    const release = liveSessions.retain();
    // Agent Session Control: title overrides and the server's Live settings
    // (summaries on or off) for the cards.
    void liveMeta.load();
    void liveServerSettings.load();
    const clock = setInterval(() => (now = Date.now()), 30_000);
    const unregister = registerLiveShortcuts({
      sessions: () => order,
      selectedId: () => liveControl.selectedId,
      select: (id) => liveControl.select(id),
      act: (session, action) => void liveControl.run(session.id, action),
      reply: (session) => liveControl.requestReply(session.id),
      staleCount: () => staleCount,
      toggleHideStale: () => setHideStale(!hideStale),
      setViewMode,
      newSession: () => void newSession(),
      blocked: () => ui.activeModal !== null || newSessionOpen || quickStarting,
    });
    return () => {
      clearInterval(clock);
      unregister();
      release();
      liveSummaries.stop();
      liveLifecycle.stopAwaiting();
    };
  });

  const all = $derived(liveSessions.sessions);
  const staleCount = $derived(all.filter((s) => s.stale).length);
  const unhidden = $derived(hideStale ? all.filter((s) => !s.stale) : all);
  const shown = $derived(
    unhidden.filter((s) => matchesLiveFilter(s, liveFilters, liveMeta.title(s))),
  );
  // The counts filter the page, so they count what it can show.
  const counts = $derived(countByStatus(unhidden));
  const filterSections = $derived([
    {
      title: m.live_filter_terminal(),
      // Indexes, not values, in the IDs: the menu turns them into element
      // IDs, where two paths could end up the same.
      items: terminalOptions(unhidden, liveFilters.terminals).map((option, i) => ({
        id: `terminal-${i}`,
        label: option.label,
        count: option.count,
        active: liveFilters.terminals.has(option.value),
        onSelect: () => liveFilters.toggleTerminal(option.value),
      })),
    },
    {
      title: m.live_filter_project(),
      items: projectOptions(unhidden, liveFilters.projects).map((option, i) => ({
        id: `project-${i}`,
        label: option.label,
        description: option.value,
        count: option.count,
        active: liveFilters.projects.has(option.value),
        onSelect: () => liveFilters.toggleProject(option.value),
      })),
    },
  ]);
  const groups = $derived(groupLiveSessions(shown));
  // The order 1–9 and the arrows follow: the order the cards are drawn in.
  const order = $derived(sessionOrder(groups));
  const selected = $derived(order.find((s) => s.id === liveControl.selectedId) ?? null);
  const showHints = $derived(livePrefs.current.showHints);
  const summariesOn = $derived(liveServerSettings.current?.summaries === true);
  // Summaries show on the cards, so the button shows with them.
  const canSummarize = $derived(viewMode === "grid" && shown.some(hasTranscript));

  async function summarizeShown() {
    const failed = await liveSummaries.summarizeNow(shown);
    if (failed > 0) {
      showFlash(m.live_summarize_failed({ count: failed, countLabel: formatCount(failed) }), {
        tone: "danger",
      });
    }
  }

  // A session started in a built-in terminal opens on its page once the
  // snapshot shows it.
  $effect(() => {
    liveLifecycle.found(all);
  });

  // Summaries of the shown sessions, while the Live settings allow them.
  $effect(() => {
    if (summariesOn) liveSummaries.watch(shown);
    else liveSummaries.stop();
  });

  /** The number key of a card, shown on it while the hints show. */
  function shortcutOf(id: string): number | undefined {
    if (!showHints) return undefined;
    const index = order.findIndex((s) => s.id === id);
    return index >= 0 && index < 9 ? index + 1 : undefined;
  }

  // A click on the page outside the cards and its controls clears the
  // selection; clicks on controls act on it or on something else.
  function clearOnBackground(event: MouseEvent) {
    const target = event.target instanceof Element ? event.target : null;
    if (!target?.isConnected) return;
    if (target.closest("[data-live-session], button, a, input, label, [role='dialog']")) return;
    liveControl.select(null);
  }
  // A lone card gets no group chrome; several single-session groups share
  // one grid, each card under its own small heading.
  const multiGroups = $derived(groups.filter((g) => g.sessions.length > 1));
  const singleGroups = $derived(groups.filter((g) => g.sessions.length === 1));
  const firstLoad = $derived(liveSessions.scannedAt === null);

  const viewOptions = $derived([
    { value: "grid", label: m.live_view_grid() },
    { value: "list", label: m.live_view_list() },
  ]);

  function setViewMode(value: string) {
    viewMode = value === "list" ? "list" : "grid";
    saveViewMode(viewMode);
  }

  function setHideStale(value: boolean) {
    hideStale = value;
    saveHideStale(value);
  }
</script>

{#snippet groupHeading(group: LiveGroup, showCount: boolean)}
  <h2 class="live-group__heading" title={group.key}>
    <span class="live-group__name">{group.project}</span>
    {#if showCount}
      <span class="live-group__count">
        {m.live_group_count({
          count: group.sessions.length,
          countLabel: formatCount(group.sessions.length),
        })}
      </span>
    {/if}
  </h2>
{/snippet}

{#snippet sessionsOf(group: LiveGroup)}
  {#if viewMode === "list"}
    <div class="live-list">
      {#each group.sessions as session (session.id)}
        <LiveRow {session} {now} />
      {/each}
    </div>
  {:else}
    <div class="live-grid">
      {#each group.sessions as session (session.id)}
        <LiveCard {session} {now} shortcut={shortcutOf(session.id)} />
      {/each}
    </div>
  {/if}
{/snippet}

<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
<div class="live-page" onclick={clearOnBackground}>
  <LibraryPageHeader title={m.live_title()}>
    {#snippet trailing()}
      {#if all.length > 0}
        <span class="live-counts" role="group" aria-label={m.live_status_counts_label()}>
          {#each LIVE_STATUSES as status (status)}
            {#if counts[status] > 0 || liveFilters.statuses.has(status)}
              <button
                type="button"
                class="live-count kit-control-states"
                data-status={status}
                aria-pressed={liveFilters.statuses.has(status)}
                title={m.live_filter_status_title()}
                onclick={() => liveFilters.toggleStatus(status)}
              >
                <StatusDot status={LIVE_SESSION_STATUS[status]} label="" size={7} />
                {liveStatusCountLabel(status, counts[status])}
              </button>
            {/if}
          {/each}
        </span>
      {/if}
    {/snippet}
    {#snippet actions()}
      <div class="live-actions">
        {#if all.length > 0}
          <span class="live-search">
            <SearchInput
              bind:value={liveFilters.query}
              placeholder={m.live_filter_search_placeholder()}
              ariaLabel={m.live_filter_search_label()}
              clearLabel={m.live_filter_search_clear()}
              size="sm"
            />
          </span>
          <FilterDropdown
            label={m.live_filter_label()}
            badgeCount={liveFilters.menuCount}
            sections={filterSections}
            resetLabel={m.live_filter_reset()}
            onReset={() => liveFilters.clearMenu()}
            align="end"
            minWidth="240px"
          />
        {/if}
        <span class="live-new-split">
          <Button
            size="sm"
            disabled={liveSessions.unavailable}
            busy={quickStarting}
            busyLabel={m.live_new_starting()}
            title={m.live_new_session_title()}
            onclick={() => void newSession()}
          >
            <PlusIcon size="14" strokeWidth="2" aria-hidden="true" />
            {m.live_new_session()}
          </Button>
          <IconButton
            size="sm"
            disabled={liveSessions.unavailable}
            ariaLabel={m.live_new_options()}
            ariaHaspopup="dialog"
            title={m.live_new_options()}
            onclick={() => openNewSession(true)}
          >
            <ChevronDownIcon size="14" strokeWidth="2" aria-hidden="true" />
          </IconButton>
        </span>
        {#if canSummarize}
          <Button
            size="sm"
            busy={liveSummaries.summarizing > 0}
            busyLabel={m.live_summarize_busy()}
            title={m.live_summarize_title()}
            onclick={() => void summarizeShown()}
          >
            <SparklesIcon size="14" strokeWidth="2" aria-hidden="true" />
            {m.live_summarize()}
          </Button>
        {/if}
        {#if staleCount > 0}
          <Toggle
            checked={hideStale}
            label={m.live_hide_stale({ count: formatCount(staleCount) })}
            onchange={setHideStale}
          />
        {/if}
        <SegmentedControl
          options={viewOptions}
          value={viewMode}
          ariaLabel={m.live_view_label()}
          onchange={setViewMode}
        >
          {#snippet segment(option)}
            {#if option.value === "list"}
              <LayoutListIcon size="14" strokeWidth="2" aria-hidden="true" />
            {:else}
              <LayoutGridIcon size="14" strokeWidth="2" aria-hidden="true" />
            {/if}
          {/snippet}
        </SegmentedControl>
      </div>
    {/snippet}
  </LibraryPageHeader>

  {#if liveSessions.unavailable}
    <EmptyState
      align="top"
      title={m.live_unavailable_title()}
      description={m.live_unavailable_description()}
    >
      {#snippet icon()}
        <ActivityIcon size="24" strokeWidth="1.75" />
      {/snippet}
    </EmptyState>
  {:else if liveSessions.error && firstLoad}
    <LoadError message={liveSessions.error} onRetry={() => liveSessions.retry()} />
  {:else if firstLoad}
    <LoadingState label={m.live_loading()} />
  {:else if all.length === 0}
    <EmptyState align="top" title={m.live_empty_title()} description={m.live_empty_description()}>
      {#snippet icon()}
        <ActivityIcon size="24" strokeWidth="1.75" />
      {/snippet}
    </EmptyState>
  {:else}
    {#if liveSessions.error}
      <LoadError message={liveSessions.error} onRetry={() => liveSessions.retry()} />
    {/if}
    {#if shown.length === 0 && unhidden.length > 0}
      <EmptyState
        align="top"
        title={m.live_filter_empty_title()}
        description={m.live_filter_empty_description()}
      >
        {#snippet icon()}
          <ActivityIcon size="24" strokeWidth="1.75" />
        {/snippet}
        <Button onclick={() => liveFilters.clear()}>{m.live_filter_clear()}</Button>
        {#if hideStale && staleCount > 0}
          <Button onclick={() => setHideStale(false)}>{m.live_show_stale()}</Button>
        {/if}
      </EmptyState>
    {:else if shown.length === 0}
      <EmptyState
        align="top"
        title={m.live_all_stale_title()}
        description={m.live_all_stale_description()}
      >
        {#snippet icon()}
          <ActivityIcon size="24" strokeWidth="1.75" />
        {/snippet}
        <Button onclick={() => setHideStale(false)}>{m.live_show_stale()}</Button>
      </EmptyState>
    {:else if groups.length === 1 && shown.length === 1}
      {@render sessionsOf(groups[0]!)}
    {:else}
      <div class="live-groups">
        {#each multiGroups as group (group.key)}
          <section class="live-group">
            {@render groupHeading(group, true)}
            {@render sessionsOf(group)}
          </section>
        {/each}
        {#if singleGroups.length > 0}
          {#if viewMode === "grid"}
            <div class="live-grid">
              {#each singleGroups as group (group.key)}
                <section class="live-group">
                  {@render groupHeading(group, false)}
                  <LiveCard
                    session={group.sessions[0]!}
                    {now}
                    shortcut={shortcutOf(group.sessions[0]!.id)}
                  />
                </section>
              {/each}
            </div>
          {:else}
            {#each singleGroups as group (group.key)}
              <section class="live-group">
                {@render groupHeading(group, false)}
                {@render sessionsOf(group)}
              </section>
            {/each}
          {/if}
        {/if}
      </div>
    {/if}
    {#if showHints && shown.length > 0}
      <LiveKeyboardHints
        {selected}
        {staleCount}
        {hideStale}
        onDismiss={() => livePrefs.set("showHints", false)}
      />
    {/if}
  {/if}
</div>

{#if newSessionOpen}
  <LiveNewSessionDialog
    advanced={newSessionAdvanced}
    failedFolder={newSessionFailedFolder}
    onclose={() => (newSessionOpen = false)}
  />
{/if}

<style>
  .live-page {
    max-width: 1440px;
    margin: 0 auto;
    padding: 28px 24px;
  }

  .live-counts {
    display: inline-flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 12px;
  }

  /* A status count is also its filter: pressed, it shows only that status. */
  .live-count {
    display: inline-flex;
    align-items: center;
    gap: var(--space-3);
    padding: 2px 8px;
    border: 1px solid transparent;
    border-radius: 999px;
    background: none;
    font: inherit;
    font-size: 12px;
    color: var(--text-secondary);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
    cursor: pointer;
  }

  .live-count[aria-pressed="true"] {
    border-color: var(--text-muted);
    background: var(--bg-surface);
    color: var(--text-primary);
  }

  .live-search {
    width: 200px;
  }

  .live-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 16px;
  }

  /* New session and its options button sit together. */
  .live-new-split {
    display: inline-flex;
    align-items: center;
    gap: 2px;
  }

  .live-groups {
    display: flex;
    flex-direction: column;
    gap: 24px;
  }

  .live-group {
    display: flex;
    flex-direction: column;
    gap: 8px;
    min-width: 0;
  }

  .live-group__heading {
    display: flex;
    align-items: baseline;
    gap: 8px;
    margin: 0;
    padding-bottom: 4px;
    border-bottom: 1px solid var(--border-muted);
    font-size: 13px;
    font-weight: 600;
    color: var(--text-primary);
  }

  .live-group__name {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .live-group__count {
    font-size: 11px;
    font-weight: 400;
    color: var(--text-muted);
  }

  .live-grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(320px, 1fr));
    gap: 12px;
    align-items: start;
  }

  .live-list {
    display: flex;
    flex-direction: column;
    gap: 4px;
  }
</style>
