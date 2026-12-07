<script lang="ts">
  import { Button, Modal, Tooltip } from "@kenn-io/kit-ui";
  import type { LiveSession, LiveworkRepoChanges } from "../../api/generated/index";
  import { m } from "../../i18n/index.js";
  import {
    actionKey,
    liveNextActions,
    type NextActionKind,
  } from "../../stores/liveNextActions.svelte.js";
  import { formatCount } from "../../utils/format.js";
  import { GitCommitIcon } from "./liveIcons.js";
  import { canTakePrompt, changedFileCount, changesTip, type CommitHint } from "./liveWork.js";

  /**
   * A repo's uncommitted changes. When the session edited some of them, a
   * click asks it to commit them, while it is idle; the tooltip lists its
   * files and counts the others. When it edited none (it may have used
   * shell commands or git), a click lists the files and asks the user
   * before the session is asked to commit all of them.
   */
  interface Props {
    session: LiveSession;
    changes: LiveworkRepoChanges;
    /** Text before the tip, such as the repo's path. */
    tipPrefix?: string;
    /** Offer the commit on click. Off where a failed request could not be
     * shown (the session header): the chip then only shows the changes. */
    actionable?: boolean;
  }

  let { session, changes, tipPrefix, actionable = true }: Props = $props();

  const canSend = $derived(canTakePrompt(session));
  const hint = $derived<CommitHint>(!actionable ? "none" : canSend ? "click" : "idle");
  const own = $derived(changes.own_files.length > 0);
  const kind = $derived<NextActionKind>(own ? "commit" : "commit_all");
  const offered = $derived(actionable && canSend && (own || changes.other_files > 0));
  const actionState = $derived(liveNextActions.state(session.id));
  const key = $derived(actionKey(kind, changes.path));
  let reviewing = $state(false);
  /** The changes as the dialog opened: what the user reads is what is
   * sent, while the card's list moves on. */
  let reviewed = $state({ files: 0, paths: [] as string[] });
  const unnamed = $derived(reviewed.files - reviewed.paths.length);
  const sent = $derived(actionable && actionState.done === key);
  const busy = $derived(actionState.busy === key);
  const tip = $derived(
    [tipPrefix, sent ? m.live_work_commit_sent() : changesTip(changes, hint)]
      .filter(Boolean)
      .join(" · "),
  );
  const label = $derived(
    m.live_work_changes_chip({ countLabel: formatCount(changedFileCount(changes)) }),
  );
  const visible = $derived(sent ? m.live_action_sent() : label);

  function commit(event: MouseEvent) {
    // The chip sits on the card: the click must not also select it.
    event.stopPropagation();
    if (own) {
      void liveNextActions.send(session.id, "commit", changes.path);
      return;
    }
    reviewed = { files: changes.other_files, paths: [...changes.other_paths] };
    reviewing = true;
  }

  function commitAll() {
    reviewing = false;
    // The server asks the session only while these are still the changes.
    void liveNextActions.send(session.id, "commit_all", changes.path, { paths: reviewed.paths });
  }
</script>

<Tooltip text={tip} focusable={!offered}>
  {#if offered}
    <button
      type="button"
      class="live-changes live-changes--action"
      class:live-changes--own={own}
      aria-label={`${visible}. ${tip}`}
      aria-busy={busy}
      disabled={busy}
      onclick={commit}
    >
      <GitCommitIcon size="12" strokeWidth="2" aria-hidden="true" />
      {visible}
    </button>
  {:else}
    <span class="live-changes" class:live-changes--own={own} aria-label={`${label}. ${tip}`}>
      <GitCommitIcon size="12" strokeWidth="2" aria-hidden="true" />
      {label}
    </span>
  {/if}
</Tooltip>

{#if reviewing}
  <!-- The dialog sits in the card: its clicks must not select it. -->
  <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
  <span onclick={(e) => e.stopPropagation()}>
    <Modal
      title={m.live_commit_all_title()}
      tone="warning"
      width="480px"
      closeLabel={m.live_cancel()}
      onclose={() => (reviewing = false)}
      footer={actions}
    >
      <div class="live-commit-all">
        <p>
          {m.live_commit_all_body({
            repo: changes.path,
            countLabel: formatCount(reviewed.files),
          })}
        </p>
        <ul class="live-commit-all__files">
          {#each reviewed.paths as path (path)}
            <li>{path}</li>
          {/each}
          {#if unnamed > 0}
            <li class="live-commit-all__more">
              {m.live_commit_all_more({ countLabel: formatCount(unnamed) })}
            </li>
          {/if}
        </ul>
        <!-- The user can only vouch for files the list names. -->
        <p>{unnamed > 0 ? m.live_commit_all_unnamed() : m.live_commit_all_question()}</p>
      </div>
    </Modal>
  </span>
{/if}

{#snippet actions()}
  <Button onclick={() => (reviewing = false)}>{m.live_cancel()}</Button>
  {#if unnamed === 0}
    <Button tone="info" surface="solid" onclick={commitAll}>{m.live_commit_all_confirm()}</Button>
  {/if}
{/snippet}

<style>
  .live-changes {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    min-height: 22px;
    padding: 1px 7px;
    border: 1px solid var(--border-muted);
    border-radius: var(--radius-md);
    background: var(--bg-inset);
    color: var(--text-secondary);
    font: inherit;
    font-size: 11px;
    line-height: 1;
    white-space: nowrap;
  }

  .live-changes--own {
    border-color: color-mix(in srgb, var(--accent-amber) 45%, var(--border-muted));
    background: color-mix(in srgb, var(--accent-amber) 10%, transparent);
    color: var(--accent-amber-ink);
  }

  .live-commit-all {
    display: flex;
    flex-direction: column;
    gap: 8px;
    font-size: 13px;
    line-height: 1.45;
  }

  .live-commit-all p {
    margin: 0;
  }

  .live-commit-all__files {
    margin: 0;
    padding-left: 20px;
    max-height: 200px;
    overflow: auto;
    font-family: var(--font-mono);
    font-size: 12px;
    overflow-wrap: anywhere;
  }

  .live-commit-all__more {
    font-family: inherit;
    color: var(--text-secondary);
    list-style: none;
  }

  .live-changes--action {
    cursor: pointer;
  }

  .live-changes--action:hover:not(:disabled) {
    border-color: var(--accent-amber);
  }

  .live-changes--action:focus-visible {
    outline: 2px solid var(--accent-blue);
    outline-offset: 1px;
  }
</style>
