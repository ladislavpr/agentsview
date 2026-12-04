<script lang="ts">
  import { Button, Card } from "@kenn-io/kit-ui";
  import { onMount } from "svelte";
  import { LiveService, type LiveImportResponse } from "../../api/generated/index";
  import { m } from "../../i18n/index.js";
  import { livePrefs, type LivePrefs } from "../../stores/livePrefs.svelte.js";
  import { liveRefusal } from "../../stores/liveRefusal.js";
  import { failureMessage } from "../../utils/failure.js";
  import { formatCount } from "../../utils/format.js";
  import {
    browserPrefsPatch,
    importChangesSomething,
    prefLabel,
    settingLabel,
    skipReason,
    STALE_THRESHOLD_KEY,
  } from "./liveImport.js";

  /**
   * Agent Session Control: a one-time import of the earlier app's
   * settings, shown while its files are on this machine and an import would
   * change something here. It previews what
   * the import would do (the server's dry run), imports on request, keeps
   * the earlier app's browser-side preferences in this browser, and then
   * shows what it imported and what it left out. The server only reads
   * the earlier app's files.
   */
  interface Props {
    /** After an import: the Live settings changed on the server. */
    onimported: () => void;
  }

  let { onimported }: Props = $props();

  let preview = $state<LiveImportResponse | null>(null);
  let result = $state<{ answer: LiveImportResponse; prefs: Partial<LivePrefs> } | null>(null);
  let importing = $state(false);
  let error: string | null = $state(null);

  onMount(() => {
    // Nothing to offer when the server cannot tell: the card stays away.
    LiveService.getApiV1LiveImportLegacy().then(
      (answer) => (preview = answer),
      () => {},
    );
  });

  async function runImport() {
    if (importing) return;
    importing = true;
    error = null;
    try {
      const answer = await LiveService.postApiV1LiveImportLegacy();
      const prefs = browserPrefsPatch(answer.browser_prefs, livePrefs.current, livePrefs.stored);
      livePrefs.merge(prefs);
      result = { answer, prefs };
      onimported();
    } catch (err) {
      error = liveRefusal(err) ?? m.settings_live_import_failed({ detail: failureMessage(err) });
    } finally {
      importing = false;
    }
  }

  const shown = $derived(result?.answer ?? preview);
  // The card stays away once an import would change nothing here: the
  // earlier app's files stay on the machine, but there is nothing to offer.
  const offered = $derived(
    preview !== null && importChangesSomething(preview, livePrefs.current, livePrefs.stored),
  );
  const prefs = $derived(
    result
      ? result.prefs
      : preview
        ? browserPrefsPatch(preview.browser_prefs, livePrefs.current, livePrefs.stored)
        : {},
  );
  const changes = $derived(
    shown
      ? [
          ...shown.imported.settings.map(settingLabel),
          ...(Object.keys(prefs) as (keyof LivePrefs)[]).map(prefLabel),
          ...(shown.imported.titles > 0
            ? [
                m.settings_live_import_titles({
                  count: shown.imported.titles,
                  countLabel: formatCount(shown.imported.titles),
                }),
              ]
            : []),
        ]
      : [],
  );
  const skipped = $derived(
    shown
      ? [
          ...shown.skipped,
          ...(shown.browser_prefs.stale_threshold_minutes !== undefined
            ? [{ key: STALE_THRESHOLD_KEY, reason: "not_carried_over", count: undefined }]
            : []),
        ]
      : [],
  );
</script>

{#if result || (preview?.available && offered)}
  <Card level="inset" title={m.settings_live_import_title()}>
    <div class="live-import" data-testid="live-import">
      {#if !result}
        <p class="live-import__hint">{m.settings_live_import_description()}</p>
      {/if}
      {#if changes.length > 0}
        <div class="live-import__group">
          <span class="live-import__label">
            {result ? m.settings_live_import_done() : m.settings_live_import_would()}
          </span>
          <ul class="live-import__list" data-testid="live-import-changes">
            {#each changes as change, i (i)}
              <li>{change}</li>
            {/each}
          </ul>
        </div>
      {:else}
        <p class="live-import__hint" role="status">
          {m.settings_live_import_nothing_done()}
        </p>
      {/if}
      {#if skipped.length > 0}
        <div class="live-import__group">
          <span class="live-import__label">{m.settings_live_import_skipped()}</span>
          <ul class="live-import__list" data-testid="live-import-skipped">
            {#each skipped as skip, i (i)}
              <li>
                <code>{skip.key}</code>:
                {skip.count
                  ? m.settings_live_import_reason_count({
                      reason: skipReason(skip.reason),
                      count: skip.count,
                      countLabel: formatCount(skip.count),
                    })
                  : skipReason(skip.reason)}
              </li>
            {/each}
          </ul>
        </div>
      {/if}
      {#if result}
        <p class="live-import__hint" role="status">{m.settings_live_import_finished()}</p>
      {:else}
        <div>
          <Button
            size="sm"
            tone="info"
            surface="solid"
            busy={importing}
            busyLabel={m.settings_live_importing()}
            onclick={() => void runImport()}>{m.settings_live_import()}</Button
          >
        </div>
      {/if}
      {#if error}
        <p class="live-import__error" role="alert">{error}</p>
      {/if}
    </div>
  </Card>
{/if}

<style>
  .live-import {
    display: flex;
    flex-direction: column;
    gap: 8px;
    min-width: 0;
  }

  .live-import__group {
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  .live-import__label {
    font-size: 12px;
    font-weight: 600;
    color: var(--text-primary);
  }

  .live-import__list {
    margin: 0;
    padding-left: 18px;
    font-size: 12px;
    color: var(--text-secondary);
    overflow-wrap: anywhere;
  }

  .live-import__list code {
    font-family: var(--font-mono);
  }

  .live-import__hint {
    margin: 0;
    font-size: 12px;
    color: var(--text-muted);
  }

  .live-import__error {
    margin: 0;
    font-size: 12px;
    color: var(--accent-red-ink);
  }
</style>
