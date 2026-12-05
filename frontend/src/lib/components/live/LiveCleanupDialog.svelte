<script lang="ts">
  import { Button, Checkbox, Modal, showFlash } from "@kenn-io/kit-ui";
  import { m } from "../../i18n/index.js";
  import { liveLifecycle } from "../../stores/liveLifecycle.svelte.js";
  import { formatCount } from "../../utils/format.js";
  import type { WorkAtRisk } from "./liveWork.js";

  /**
   * Asks before a session's worktree is cleaned up, and cleans it up: a
   * running session's from its card, an ended session's from its page. A
   * clean-up that would lose work names it and asks the user to tick that
   * they accept the loss. The server checks again: when it finds work to
   * lose, or a worktree other than the one shown, the dialog shows what it
   * found and asks again.
   */
  interface Props {
    sessionId: string;
    /** The worktree folder shown, sent as the one the user confirmed. */
    path: string;
    branch?: string;
    /** The session's claude has ended: nothing is closed first. */
    ended?: boolean;
    /** What the session's snapshot shows would be lost, if anything. */
    risk?: WorkAtRisk | null;
    onclose: () => void;
  }

  let { sessionId, path, branch = "", ended = false, risk = null, onclose }: Props = $props();

  // The dialog starts from what it was opened with; the server's answers
  // replace it.
  // svelte-ignore state_referenced_locally
  let shownPath = $state(path);
  // svelte-ignore state_referenced_locally
  let atRisk: WorkAtRisk | null = $state(risk);
  let pathChanged = $state(false);
  let acceptedLoss = $state(false);
  let running = $state(false);

  const riskLines = $derived.by(() => {
    if (!atRisk) return [];
    return [
      ...(atRisk.uncommitted > 0
        ? [
            m.live_cleanup_risk_uncommitted({
              count: atRisk.uncommitted,
              countLabel: formatCount(atRisk.uncommitted),
            }),
          ]
        : []),
      ...atRisk.unpushed.map((name) => m.live_cleanup_risk_unpushed({ branch: name })),
      ...(atRisk.unpushedCommits
        ? [
            m.live_cleanup_risk_unpushed_commits({
              count: atRisk.unpushedCommits,
              countLabel: formatCount(atRisk.unpushedCommits),
            }),
          ]
        : []),
    ];
  });

  const body = $derived.by(() => {
    const removed = ended
      ? m.live_cleanup_body_ended({ path: shownPath })
      : m.live_cleanup_body({ path: shownPath });
    if (pathChanged) return [m.live_cleanup_path_changed(), removed];
    return [removed, ...(branch ? [m.live_cleanup_branch({ branch })] : [])];
  });

  async function run() {
    running = true;
    const outcome = await liveLifecycle.teardown(sessionId, "cleanup", {
      expected_path: shownPath,
      force: acceptedLoss && atRisk !== null,
    });
    running = false;
    if (outcome.ok) {
      onclose();
      showFlash(outcome.notice, { tone: "success" });
      return;
    }
    const conflict = outcome.conflict;
    if (!conflict) {
      onclose();
      showFlash(outcome.error, { tone: "danger", durationMs: 8000 });
      return;
    }
    acceptedLoss = false;
    if (conflict.kind === "would_lose_work") {
      atRisk = {
        uncommitted: conflict.uncommitted,
        unpushed: [],
        unpushedCommits: conflict.unpushedCommits,
      };
    } else {
      // A changed worktree drops the risk shown for the old one: the server
      // checks the new one before it removes anything.
      atRisk = null;
      shownPath = conflict.path;
      pathChanged = true;
    }
  }
</script>

{#snippet actions()}
  <Button onclick={onclose}>{m.live_cancel()}</Button>
  <Button
    tone="danger"
    surface="solid"
    busy={running}
    disabled={riskLines.length > 0 && !acceptedLoss}
    onclick={() => void run()}
    >{atRisk ? m.live_cleanup_confirm_risky() : m.live_cleanup_confirm()}</Button
  >
{/snippet}

<Modal
  title={m.live_cleanup_title()}
  tone="danger"
  width="440px"
  closeLabel={m.live_cancel()}
  {onclose}
  footer={actions}
>
  <div class="live-confirm" data-live-confirm="cleanup">
    {#each body as line, i (i)}
      <p>{line}</p>
    {/each}
    {#if riskLines.length > 0}
      <div class="live-confirm__risk" role="alert">
        {#each riskLines as line, i (i)}
          <p>{line}</p>
        {/each}
      </div>
      <Checkbox bind:checked={acceptedLoss} label={m.live_cleanup_risk_ack()} />
    {/if}
  </div>
</Modal>

<style>
  .live-confirm {
    display: flex;
    flex-direction: column;
    gap: 8px;
    font-size: 13px;
    line-height: 1.5;
    color: var(--text-secondary);
  }

  .live-confirm p {
    margin: 0;
    overflow-wrap: anywhere;
  }

  .live-confirm__risk {
    display: flex;
    flex-direction: column;
    gap: 4px;
    color: var(--accent-red-ink);
  }
</style>
