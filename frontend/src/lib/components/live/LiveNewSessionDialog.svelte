<script lang="ts">
  import {
    Button,
    EmptyState,
    Modal,
    SegmentedControl,
    Spinner,
    TextInput,
    Toggle,
    Typeahead,
    showFlash,
  } from "@kenn-io/kit-ui";
  import { onMount } from "svelte";
  import { LiveService, type LivelifecycleRepo } from "../../api/generated/index";
  import { m } from "../../i18n/index.js";
  import { FolderIcon } from "../../icons.js";
  import { createdNotice, createError, liveLifecycle } from "../../stores/liveLifecycle.svelte.js";
  import {
    LIVE_TERMINALS,
    liveServerSettings,
    type LiveTerminalChoice,
  } from "../../stores/liveServerSettings.svelte.js";
  import { liveRefusal } from "../../stores/liveRefusal.js";
  import { router } from "../../stores/router.svelte.js";
  import { failureMessage } from "../../utils/failure.js";
  import { terminalChoiceLabel } from "./liveView.js";

  /**
   * Starts a Claude Code session in one of the repositories under the
   * configured folders: in the repository itself, or on a branch in its
   * own worktree; in the built-in terminal, a terminal app or tmux. The
   * server builds the command; the dialog names the repository and branch.
   */
  interface Props {
    onclose: () => void;
  }

  let { onclose }: Props = $props();

  let repos: LivelifecycleRepo[] = $state([]);
  let rootsConfigured = $state(true);
  let loading = $state(true);
  let loadError: string | null = $state(null);
  let repo = $state("");
  let branch = $state("");
  let baseBranch = $state("");
  let terminal = $state<LiveTerminalChoice>("builtin");
  /** The user picked a terminal: the server's default, if it arrives
   * later, does not replace it. */
  let terminalPicked = false;
  let tmux = $state(false);
  let starting = $state(false);
  let error: string | null = $state(null);
  /** The server has no repository folders: point to the settings. */
  let noRoots = $state(false);

  const options = $derived(repos.map((r) => ({ name: r.path, label: r.name, meta: r.path })));
  const terminalOptions = $derived(
    LIVE_TERMINALS.map((value) => ({ value, label: terminalChoiceLabel(value) })),
  );
  const forcedTmux = $derived(terminal === "tmux");
  const errorId = "live-new-error";

  async function loadRepos() {
    loading = true;
    loadError = null;
    try {
      const response = await LiveService.getApiV1LiveRepos();
      repos = response.repos ?? [];
      rootsConfigured = response.roots_configured;
    } catch (err) {
      loadError = liveRefusal(err) ?? failureMessage(err);
    } finally {
      loading = false;
    }
  }

  onMount(() => {
    void loadRepos();
    void liveServerSettings.load().then((settings) => {
      if (settings && !terminalPicked) terminal = settings.default_terminal;
    });
  });

  async function start() {
    if (!repo || starting) return;
    starting = true;
    error = null;
    noRoots = false;
    const name = branch.trim();
    try {
      const created = await liveLifecycle.create({
        repo,
        ...(name ? { branch: name } : {}),
        ...(name && baseBranch.trim() ? { base_branch: baseBranch.trim() } : {}),
        terminal,
        tmux: forcedTmux || tmux,
      });
      onclose();
      showFlash(created.terminal_id ? m.live_new_started_builtin() : createdNotice(created), {
        tone: "success",
      });
    } catch (err) {
      error = createError(err);
      noRoots = error === m.live_new_error_no_roots();
    } finally {
      starting = false;
    }
  }

  function openSettings() {
    onclose();
    router.navigate("settings", { panel: "live" });
  }
</script>

{#snippet footer()}
  <Button onclick={onclose}>{m.live_cancel()}</Button>
  <Button
    tone="info"
    surface="solid"
    disabled={!repo}
    busy={starting}
    busyLabel={m.live_new_starting()}
    ariaDescribedby={error ? errorId : undefined}
    onclick={() => void start()}>{m.live_new_start()}</Button
  >
{/snippet}

{#snippet settingsLink()}
  <Button onclick={openSettings}>{m.live_new_open_settings()}</Button>
{/snippet}

<Modal
  title={m.live_new_title()}
  width="520px"
  closeLabel={m.live_cancel()}
  {onclose}
  footer={rootsConfigured && !loadError ? footer : undefined}
>
  <div class="live-new" data-testid="live-new-session">
    {#if loading}
      <div class="live-new__loading" role="status">
        <span aria-hidden="true"><Spinner size={14} /></span>
        {m.live_new_repos_loading()}
      </div>
    {:else if loadError}
      <p class="live-new__error" role="alert">{m.live_new_repos_failed({ detail: loadError })}</p>
    {:else if !rootsConfigured}
      <EmptyState title={m.live_new_no_roots_title()} description={m.live_new_no_roots_description()}>
        {#snippet icon()}
          <FolderIcon size="24" strokeWidth="1.75" />
        {/snippet}
        {@render settingsLink()}
      </EmptyState>
    {:else}
      <div class="live-new__field">
        <span class="live-new__label" id="live-new-repo-label">{m.live_new_repo_label()}</span>
        {#if repos.length === 0}
          <p class="live-new__hint">{m.live_new_no_repos()}</p>
        {:else}
          <Typeahead
            {options}
            value={repo}
            fallbackLabel={m.live_new_repo_choose()}
            placeholder={m.live_new_repo_placeholder()}
            emptyLabel={m.live_new_repo_empty()}
            title={m.live_new_repo_label()}
            highlightFirstOption
            onselect={(value) => {
              repo = value;
            }}
          />
        {/if}
      </div>
      <label class="live-new__field">
        <span class="live-new__label">{m.live_new_branch_label()}</span>
        <TextInput
          bind:value={branch}
          block
          size="md"
          placeholder={m.live_new_branch_placeholder()}
          autocomplete="off"
        />
        <span class="live-new__hint">{m.live_new_branch_hint()}</span>
      </label>
      <label class="live-new__field">
        <span class="live-new__label">{m.live_new_base_label()}</span>
        <TextInput
          bind:value={baseBranch}
          block
          size="md"
          disabled={!branch.trim()}
          placeholder={m.live_new_base_placeholder()}
          autocomplete="off"
        />
        <span class="live-new__hint">{m.live_new_base_hint()}</span>
      </label>
      <div class="live-new__field">
        <span class="live-new__label">{m.live_new_terminal_label()}</span>
        <SegmentedControl
          options={terminalOptions}
          value={terminal}
          ariaLabel={m.live_new_terminal_label()}
          onchange={(value) => {
            terminalPicked = true;
            terminal = value as LiveTerminalChoice;
          }}
        />
      </div>
      <div class="live-new__field">
        <Toggle
          checked={forcedTmux || tmux}
          disabled={forcedTmux}
          label={m.live_new_tmux_label()}
          onchange={(on) => (tmux = on)}
        />
        <span class="live-new__hint">
          {forcedTmux ? m.live_new_tmux_forced() : m.live_new_tmux_hint()}
        </span>
      </div>
      {#if error}
        <div class="live-new__error-row">
          <p id={errorId} class="live-new__error" role="alert">{error}</p>
          {#if noRoots}
            {@render settingsLink()}
          {/if}
        </div>
      {/if}
    {/if}
  </div>
</Modal>

<style>
  .live-new {
    display: flex;
    flex-direction: column;
    gap: 12px;
    min-width: 0;
  }

  .live-new__loading {
    display: flex;
    align-items: center;
    gap: 8px;
    font-size: 13px;
    color: var(--text-secondary);
  }

  .live-new__field {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 4px;
    min-width: 0;
  }

  label.live-new__field,
  .live-new__field :global(.kit-typeahead) {
    align-items: stretch;
    width: 100%;
  }

  .live-new__label {
    font-size: 12px;
    font-weight: 600;
    color: var(--text-primary);
  }

  .live-new__hint {
    margin: 0;
    font-size: 11px;
    line-height: 1.4;
    color: var(--text-muted);
  }

  .live-new__error-row {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 8px;
  }

  .live-new__error {
    margin: 0;
    font-size: 12px;
    line-height: 1.4;
    color: var(--accent-red-ink);
    overflow-wrap: anywhere;
  }
</style>
