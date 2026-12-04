<script lang="ts">
  import { Button, Checkbox, Modal } from "@kenn-io/kit-ui";
  import { formatCount } from "../../utils/format.js";
  import { formatDateTime, m } from "../../i18n/index.js";
  import { liveApprovals } from "../../stores/liveApprovals.svelte.js";

  /**
   * Agent Session Control: asks the user, on any page, whether an agent
   * may resume a past session. One request at a time, oldest first; it
   * closes when answered here or elsewhere, or when it expires. Every fact
   * comes from the server's own records and renders as text only. The
   * session's own first message or a rename may have set its title, so
   * the title is labelled as the session's, below the facts the server
   * vouches for: the short ID, project, folder and last activity.
   *
   * The dialog takes focus only once shown, on itself rather than a
   * button, so a key typed into a terminal a moment before answers
   * nothing. Escape declines, as the earlier app's dialog did.
   */

  const request = $derived(liveApprovals.current);
  // Unticked again for each new request.
  let dontAskAgain = $derived.by(() => {
    void request?.id;
    return false;
  });
  const more = $derived(Math.max(0, liveApprovals.pending.length - 1));
</script>

{#snippet footer()}
  <Button
    disabled={liveApprovals.answering}
    onclick={() => void liveApprovals.answer(false)}>{m.live_approval_deny()}</Button
  >
  <Button
    tone="info"
    surface="solid"
    busy={liveApprovals.answering}
    busyLabel={m.live_approval_answering()}
    onclick={() => void liveApprovals.answer(true, dontAskAgain)}>{m.live_approval_allow()}</Button
  >
{/snippet}

{#if request}
  <Modal
    title={m.live_approval_title()}
    width="480px"
    closeLabel={m.live_approval_deny()}
    closeOnOverlayClick={false}
    onclose={() => void liveApprovals.answer(false)}
    {footer}
  >
    <div class="live-approval" data-testid="live-approval">
      <dl class="live-approval__facts">
        <dt>{m.live_approval_session()}</dt>
        <dd class="live-approval__mono" data-testid="live-approval-short-id">{request.short_id}</dd>
        <dt>{m.live_approval_project()}</dt>
        <dd class="live-approval__project">{request.project}</dd>
        <dt>{m.live_approval_folder()}</dt>
        <dd class="live-approval__mono">{request.folder}</dd>
        <dt>{m.live_approval_last_activity()}</dt>
        <dd data-testid="live-approval-last-activity">
          {formatDateTime(request.last_activity, { dateStyle: "medium", timeStyle: "short" })}
        </dd>
        <dt>{m.live_approval_title_label()}</dt>
        <dd>{request.title?.trim() || m.live_untitled()}</dd>
      </dl>
      <p class="live-approval__hint">{m.live_approval_detail()}</p>
      <Checkbox
        checked={dontAskAgain}
        label={m.live_approval_dont_ask()}
        onchange={(on) => (dontAskAgain = on)}
      />
      <div class="live-approval__meta">
        <span role="timer">{m.live_approval_expires({
            count: liveApprovals.secondsLeft,
            countLabel: formatCount(liveApprovals.secondsLeft),
          })}</span>
        {#if more > 0}
          <span>{m.live_approval_more({ count: more, countLabel: formatCount(more) })}</span>
        {/if}
      </div>
      {#if liveApprovals.error}
        <p class="live-approval__error" role="alert">{liveApprovals.error}</p>
      {/if}
    </div>
  </Modal>
{/if}

<style>
  .live-approval {
    display: flex;
    flex-direction: column;
    gap: 12px;
    min-width: 0;
  }

  .live-approval__facts {
    display: grid;
    grid-template-columns: max-content minmax(0, 1fr);
    gap: 4px 12px;
    margin: 0;
    font-size: 13px;
  }

  .live-approval__facts dt {
    color: var(--text-muted);
  }

  .live-approval__facts dd {
    margin: 0;
    color: var(--text-primary);
    overflow-wrap: anywhere;
  }

  .live-approval__project {
    font-weight: 600;
  }

  .live-approval__mono {
    font-family: var(--font-mono);
    font-size: 12px;
  }

  .live-approval__hint {
    margin: 0;
    font-size: 12px;
    line-height: 1.4;
    color: var(--text-muted);
  }

  .live-approval__meta {
    display: flex;
    justify-content: space-between;
    gap: 12px;
    font-size: 12px;
    color: var(--text-muted);
  }

  .live-approval__error {
    margin: 0;
    font-size: 12px;
    color: var(--accent-red-ink);
  }
</style>
