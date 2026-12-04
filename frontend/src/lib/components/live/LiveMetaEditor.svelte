<script lang="ts">
  import { Button, TextInput } from "@kenn-io/kit-ui";
  import { untrack } from "svelte";
  import type { LiveSession } from "../../api/generated/index";
  import { m } from "../../i18n/index.js";
  import { isComposingKey } from "../../search/find-input.js";
  import {
    META_DESCRIPTION_MAX,
    META_TITLE_MAX,
    liveMeta,
  } from "../../stores/liveMeta.svelte.js";

  /**
   * Edits the title and description shown for a running session in place
   * of its own. Enter saves, Escape cancels; empty fields bring back the
   * session's own title.
   */
  interface Props {
    session: LiveSession;
  }

  let { session }: Props = $props();

  // The editor mounts for one edit and starts from the values of then.
  const saved = untrack(() => liveMeta.byId[session.id]);
  let title = $state(untrack(() => saved?.title ?? session.title ?? ""));
  let description = $state(saved?.description ?? "");
  let saving = $state(false);
  let error: string | null = $state(null);
  const errorId = $derived(`live-meta-error-${session.id}`);

  async function save() {
    if (saving) return;
    saving = true;
    error = null;
    // An unchanged title is the session's own: keep none in its place.
    const override = title.trim() === (session.title ?? "").trim() && !saved?.title ? "" : title;
    error = await liveMeta.save(
      session.id,
      override.slice(0, META_TITLE_MAX),
      description.slice(0, META_DESCRIPTION_MAX),
    );
    saving = false;
    if (error === null) liveMeta.editing = null;
  }

  function cancel() {
    liveMeta.editing = null;
  }

  function onkeydown(event: KeyboardEvent) {
    // Enter and Escape also confirm or drop an IME candidate.
    if (isComposingKey(event)) return;
    if (event.key === "Enter") {
      event.preventDefault();
      void save();
    } else if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      cancel();
    }
  }
</script>

<!-- Clicks in the editor stay off the card. -->
<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
<div class="live-meta" onclick={(e) => e.stopPropagation()}>
  <TextInput
    bind:value={title}
    size="sm"
    block
    autofocus
    ariaLabel={m.live_meta_title_label()}
    placeholder={m.live_meta_title_placeholder()}
    ariaDescribedby={error ? errorId : undefined}
    {onkeydown}
  />
  <TextInput
    bind:value={description}
    size="sm"
    block
    ariaLabel={m.live_meta_description_label()}
    placeholder={m.live_meta_description_placeholder()}
    {onkeydown}
  />
  <div class="live-meta__actions">
    <Button size="sm" surface="solid" tone="info" busy={saving} onclick={() => void save()}>
      {m.live_meta_save()}
    </Button>
    <Button size="sm" onclick={cancel}>{m.live_cancel()}</Button>
    <span class="live-meta__hint">{m.live_meta_hint()}</span>
  </div>
  {#if error}
    <p id={errorId} class="live-meta__error" role="alert">{error}</p>
  {/if}
</div>

<style>
  .live-meta {
    display: flex;
    flex-direction: column;
    gap: 6px;
    min-width: 0;
  }

  .live-meta__actions {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 6px;
  }

  .live-meta__hint {
    font-size: 11px;
    color: var(--text-muted);
  }

  .live-meta__error {
    margin: 0;
    font-size: 12px;
    color: var(--accent-red-ink);
  }
</style>
