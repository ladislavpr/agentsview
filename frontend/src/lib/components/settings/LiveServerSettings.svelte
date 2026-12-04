<script lang="ts">
  import {
    Button,
    IconButton,
    SegmentedControl,
    Spinner,
    TextInput,
    Toggle,
  } from "@kenn-io/kit-ui";
  import { onMount } from "svelte";
  import type { LivelivecfgSettings } from "../../api/generated/index";
  import { m } from "../../i18n/index.js";
  import { XIcon } from "../../icons.js";
  import { terminalChoiceLabel } from "../live/liveView.js";
  import LiveImportCard from "./LiveImportCard.svelte";
  import {
    LIVE_TERMINALS,
    liveServerSettings,
    validFolder,
    type LiveTerminalChoice,
  } from "../../stores/liveServerSettings.svelte.js";

  /**
   * Agent Session Control: the server's [live] settings in config.toml:
   * where repositories and new worktrees live, where new sessions open,
   * whether running sessions get summaries, what Open PR types, and
   * whether an agent may resume a session without asking. The
   * server takes them all at once, so the form saves them together.
   */

  /** The settings the form was filled from: Save sends only what changed
   * since, over the server's current values. */
  let base: LivelivecfgSettings | null = null;
  let draft: LivelivecfgSettings | null = $state(null);
  let saving = $state(false);
  let saveError: string | null = $state(null);
  let saved = $state(false);
  // Fields the server would refuse, by name ("root-<index>", "worktree").
  let invalid: Record<string, true> = $state({});

  function edit(settings: LivelivecfgSettings) {
    base = settings;
    draft = { ...settings, repo_roots: [...settings.repo_roots] };
  }

  onMount(() => {
    void liveServerSettings.load(true).then((settings) => {
      if (settings) edit(settings);
    });
  });

  const terminalOptions = $derived(
    LIVE_TERMINALS.map((value) => ({ value, label: terminalChoiceLabel(value) })),
  );

  function change(patch: Partial<LivelivecfgSettings>) {
    if (!draft) return;
    draft = { ...draft, ...patch };
    saved = false;
  }

  function setRoot(index: number, value: string) {
    if (!draft) return;
    const roots = [...draft.repo_roots];
    roots[index] = value;
    change({ repo_roots: roots });
    delete invalid[`root-${index}`];
  }

  function addRoot() {
    if (!draft) return;
    change({ repo_roots: [...draft.repo_roots, ""] });
  }

  function removeRoot(index: number) {
    if (!draft) return;
    change({ repo_roots: draft.repo_roots.filter((_, i) => i !== index) });
    invalid = {};
  }

  /** Marks the folders the server would refuse; true when none. */
  function validate(settings: LivelivecfgSettings): boolean {
    const next: Record<string, true> = {};
    settings.repo_roots.forEach((root, i) => {
      if (root.trim() && !validFolder(root.trim())) next[`root-${i}`] = true;
    });
    if (settings.worktree_dir.trim() && !validFolder(settings.worktree_dir.trim())) {
      next.worktree = true;
    }
    invalid = next;
    return Object.keys(next).length === 0;
  }

  async function save() {
    if (!draft || !base || saving) return;
    saveError = null;
    saved = false;
    if (!validate(draft)) return;
    saving = true;
    saveError = await liveServerSettings.save(draft, base);
    saving = false;
    if (saveError === null && liveServerSettings.current) {
      edit(liveServerSettings.current);
      saved = true;
    }
  }
</script>

<div class="live-server" aria-labelledby="live-server-title">
  <h3 id="live-server-title" class="live-server__title">{m.settings_live_server_title()}</h3>
  {#if liveServerSettings.unavailable}
    <p class="setting-hint" role="status">{m.settings_live_server_unavailable()}</p>
  {:else if liveServerSettings.error && !draft}
    <p class="live-server__error" role="alert">
      {m.settings_live_load_failed({ detail: liveServerSettings.error })}
    </p>
    <div>
      <Button size="sm" onclick={() => void liveServerSettings.load(true).then((s) => s && edit(s))}
        >{m.settings_live_retry()}</Button
      >
    </div>
  {:else if !draft}
    <Spinner size={14} label={m.settings_live_loading()} />
  {:else}
    <LiveImportCard
      onimported={() => void liveServerSettings.load(true).then((s) => s && edit(s))}
    />
    <fieldset class="live-server__field">
      <legend class="setting-label">{m.settings_live_repo_roots()}</legend>
      <p class="setting-hint">{m.settings_live_repo_roots_hint()}</p>
      {#if draft.repo_roots.length === 0}
        <p class="setting-hint live-server__empty">{m.settings_live_repo_roots_empty()}</p>
      {/if}
      {#each draft.repo_roots as root, i (i)}
        <div class="live-server__root">
          <TextInput
            value={root}
            block
            size="md"
            invalid={invalid[`root-${i}`] === true}
            ariaLabel={m.settings_live_repo_root_label({ index: String(i + 1) })}
            ariaDescribedby={invalid[`root-${i}`] ? `live-root-error-${i}` : undefined}
            placeholder={m.settings_live_repo_roots_placeholder()}
            oninput={(value) => setRoot(i, value)}
          />
          <IconButton
            size="sm"
            ariaLabel={m.settings_live_repo_root_remove({ path: root || String(i + 1) })}
            onclick={() => removeRoot(i)}
          >
            <XIcon size="14" strokeWidth="2" aria-hidden="true" />
          </IconButton>
        </div>
        {#if invalid[`root-${i}`]}
          <p id={`live-root-error-${i}`} class="live-server__error" role="alert">
            {m.settings_live_invalid_folder()}
          </p>
        {/if}
      {/each}
      <div>
        <Button size="sm" onclick={addRoot}>{m.settings_live_repo_roots_add()}</Button>
      </div>
    </fieldset>

    <label class="live-server__field">
      <span class="setting-label">{m.settings_live_worktree_dir()}</span>
      <TextInput
        value={draft.worktree_dir}
        block
        size="md"
        invalid={invalid.worktree === true}
        ariaDescribedby={invalid.worktree ? "live-worktree-error" : undefined}
        placeholder={m.settings_live_worktree_dir_placeholder()}
        oninput={(value) => {
          change({ worktree_dir: value });
          delete invalid.worktree;
        }}
      />
      <span class="setting-hint">{m.settings_live_worktree_dir_hint()}</span>
      {#if invalid.worktree}
        <span id="live-worktree-error" class="live-server__error" role="alert">
          {m.settings_live_invalid_folder()}
        </span>
      {/if}
    </label>

    <div class="live-server__field live-server__field--fit">
      <span class="setting-label">{m.settings_live_default_terminal()}</span>
      <SegmentedControl
        options={terminalOptions}
        value={draft.default_terminal}
        ariaLabel={m.settings_live_default_terminal()}
        onchange={(value) => change({ default_terminal: value as LiveTerminalChoice })}
      />
    </div>

    <div class="live-server__field">
      <div class="setting-row">
        <span class="setting-label">{m.settings_live_summaries()}</span>
        <Toggle
          checked={draft.summaries}
          ariaLabel={m.settings_live_summaries()}
          onchange={(on) => change({ summaries: on })}
        >
          {draft.summaries ? m.appearance_on() : m.appearance_off()}
        </Toggle>
      </div>
      <span class="setting-hint">{m.settings_live_summaries_note()}</span>
    </div>

    <label class="live-server__field">
      <span class="setting-label">{m.settings_live_create_pr_prompt()}</span>
      <TextInput
        value={draft.create_pr_prompt}
        block
        size="md"
        placeholder="/create-pr"
        oninput={(value) => change({ create_pr_prompt: value })}
      />
      <span class="setting-hint">{m.settings_live_create_pr_prompt_hint()}</span>
    </label>

    <div class="live-server__field">
      <div class="setting-row">
        <span class="setting-label">{m.settings_live_ask_resume()}</span>
        <Toggle
          checked={draft.ask_before_agent_resume}
          ariaLabel={m.settings_live_ask_resume()}
          onchange={(on) => change({ ask_before_agent_resume: on })}
        >
          {draft.ask_before_agent_resume ? m.appearance_on() : m.appearance_off()}
        </Toggle>
      </div>
      <span class="setting-hint">{m.settings_live_ask_resume_hint()}</span>
    </div>

    <div class="live-server__save">
      <Button
        tone="info"
        surface="solid"
        busy={saving}
        busyLabel={m.settings_live_saving()}
        onclick={() => void save()}>{m.settings_live_save()}</Button
      >
      {#if saved}
        <span class="setting-hint" role="status">{m.settings_live_saved()}</span>
      {/if}
    </div>
    {#if saveError}
      <p class="live-server__error" role="alert">{saveError}</p>
    {/if}
    <p class="setting-hint">{m.settings_live_server_note()}</p>
  {/if}
</div>

<style>
  .live-server {
    display: flex;
    flex-direction: column;
    gap: 12px;
    padding-top: 16px;
    border-top: 1px solid var(--border-muted);
  }

  .live-server__title {
    margin: 0;
    font-size: 13px;
    font-weight: 600;
    color: var(--text-primary);
  }

  .live-server__field {
    display: flex;
    flex-direction: column;
    gap: 6px;
    min-width: 0;
    margin: 0;
    padding: 0;
    border: 0;
  }

  /* The terminal choice keeps its own width. */
  .live-server__field--fit {
    align-items: flex-start;
  }

  .live-server__root {
    display: flex;
    align-items: center;
    gap: 6px;
  }

  .live-server__save {
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .live-server__error {
    margin: 0;
    font-size: 12px;
    color: var(--accent-red-ink);
  }

  .setting-hint {
    margin: 0;
    font-size: 12px;
    color: var(--text-muted);
  }
</style>
