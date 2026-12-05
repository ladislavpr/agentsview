<script lang="ts">
  import {
    Button,
    Checkbox,
    Disclosure,
    Modal,
    SegmentedControl,
    TextInput,
    Toggle,
    Typeahead,
    showFlash,
  } from "@kenn-io/kit-ui";
  import { onMount } from "svelte";
  import { LiveService } from "../../api/generated/index";
  import { m } from "../../i18n/index.js";
  import { createError, liveLifecycle, startedNotice } from "../../stores/liveLifecycle.svelte.js";
  import {
    LIVE_TERMINALS,
    liveServerSettings,
    validFolder,
    type LiveTerminalChoice,
  } from "../../stores/liveServerSettings.svelte.js";
  import { liveRefusal } from "../../stores/liveRefusal.js";
  import { failureMessage } from "../../utils/failure.js";
  import { folderName, terminalChoiceLabel } from "./liveView.js";

  /**
   * Starts a Claude Code session in a folder: one recent sessions ran in,
   * or any path typed. The folder can become the default that New session
   * starts in without asking. Advanced holds a branch in its own worktree,
   * the terminal and tmux. The server builds the command.
   */
  interface Props {
    onclose: () => void;
    /** Opens with Advanced expanded (the button next to New session). */
    advanced?: boolean;
    /** The default folder a quick start just failed in: not preselected,
     * so the dialog does not offer the same failure again. */
    failedFolder?: string;
  }

  let { onclose, advanced = false, failedFolder = "" }: Props = $props();

  let recent: string[] = $state([]);
  let loading = $state(true);
  let loadError: string | null = $state(null);
  let folder = $state("");
  /** The user picked a folder: one the settings or the list bring later
   * does not replace it. */
  let folderPicked = false;
  let remember = $state(false);
  let branch = $state("");
  let baseBranch = $state("");
  let terminal = $state<LiveTerminalChoice>("builtin");
  /** The user picked a terminal: the server's default, if it arrives
   * later, does not replace it. */
  let terminalPicked = false;
  let tmux = $state(false);
  let starting = $state(false);
  let error: string | null = $state(null);
  // svelte-ignore state_referenced_locally
  let advancedOpen = $state(advanced);

  const options = $derived(
    recent.map((path) => ({ name: path, label: folderName(path), displayLabel: path, meta: path })),
  );
  const terminalOptions = $derived(
    LIVE_TERMINALS.map((value) => ({ value, label: terminalChoiceLabel(value) })),
  );
  const forcedTmux = $derived(terminal === "tmux");
  const folderInvalid = $derived(folder.trim() !== "" && !validFolder(folder.trim()));
  const errorId = "live-new-error";

  function pick(value: string) {
    folderPicked = true;
    folder = value;
    error = null;
  }

  async function loadFolders() {
    loading = true;
    loadError = null;
    try {
      const response = await LiveService.getApiV1LiveFolders();
      recent = response.folders ?? [];
      if (!folderPicked && !folder && recent[0]) folder = recent[0];
    } catch (err) {
      loadError = liveRefusal(err) ?? failureMessage(err);
    } finally {
      loading = false;
    }
  }

  onMount(() => {
    void loadFolders();
    void liveServerSettings.load().then((settings) => {
      if (!settings) return;
      if (!terminalPicked) terminal = settings.default_terminal;
      if (!folderPicked && settings.default_folder && settings.default_folder !== failedFolder) {
        folder = settings.default_folder;
      }
    });
  });

  /** Makes the folder the default New session starts in unasked. */
  async function rememberFolder(path: string) {
    const current = await liveServerSettings.load(true);
    const failed = current
      ? await liveServerSettings.save(
          { ...current, default_folder: path, ask_for_folder: false },
          current,
        )
      : liveServerSettings.error;
    if (failed) showFlash(m.live_new_remember_failed({ detail: failed }), { tone: "warning" });
  }

  async function start() {
    const path = folder.trim();
    if (!path || folderInvalid || starting) return;
    starting = true;
    error = null;
    const name = branch.trim();
    try {
      const created = await liveLifecycle.create({
        folder: path,
        ...(name ? { branch: name } : {}),
        ...(name && baseBranch.trim() ? { base_branch: baseBranch.trim() } : {}),
        terminal,
        tmux: forcedTmux || tmux,
      });
      onclose();
      showFlash(startedNotice(created), { tone: "success" });
      if (remember) void rememberFolder(path);
    } catch (err) {
      error = createError(err);
    } finally {
      starting = false;
    }
  }
</script>

{#snippet footer()}
  <Button onclick={onclose}>{m.live_cancel()}</Button>
  <Button
    tone="info"
    surface="solid"
    disabled={!folder.trim() || folderInvalid}
    busy={starting}
    busyLabel={m.live_new_starting()}
    ariaDescribedby={error ? errorId : undefined}
    onclick={() => void start()}>{m.live_new_start()}</Button
  >
{/snippet}

<Modal title={m.live_new_title()} width="520px" closeLabel={m.live_cancel()} {onclose} {footer}>
  <div class="live-new" data-testid="live-new-session">
    <div class="live-new__field">
      <span class="live-new__label">{m.live_new_folder_label()}</span>
      <Typeahead
        {options}
        value={folder}
        allowCustom
        customLabel={m.live_new_folder_use({ query: "{query}" })}
        loading={loading && recent.length === 0}
        loadingLabel={m.live_new_folders_loading()}
        fallbackLabel={m.live_new_folder_choose()}
        placeholder={m.live_new_folder_placeholder()}
        emptyLabel={m.live_new_folder_empty()}
        title={m.live_new_folder_label()}
        highlightFirstOption
        onselect={pick}
      />
      {#if folderInvalid}
        <p class="live-new__error" role="alert">{m.settings_live_invalid_folder()}</p>
      {:else if loadError}
        <p class="live-new__hint">{m.live_new_folders_failed({ detail: loadError })}</p>
      {/if}
    </div>
    <div class="live-new__field">
      <Checkbox bind:checked={remember} label={m.live_new_remember()} />
      <span class="live-new__hint">{m.live_new_remember_hint()}</span>
    </div>
    <Disclosure title={m.live_new_advanced()} variant="plain" bind:open={advancedOpen}>
      <div class="live-new">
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
      </div>
    </Disclosure>
    {#if error}
      <p id={errorId} class="live-new__error" role="alert">{error}</p>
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

  .live-new__error {
    margin: 0;
    font-size: 12px;
    line-height: 1.4;
    color: var(--accent-red-ink);
    overflow-wrap: anywhere;
  }
</style>
