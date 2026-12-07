<script lang="ts">
  import { Button } from "@kenn-io/kit-ui";
  import type { LiveSession } from "../../api/generated/index";
  import { m } from "../../i18n/index.js";
  import { actionKey, liveNextActions } from "../../stores/liveNextActions.svelte.js";
  import { GitPullRequestCreateIcon } from "./liveIcons.js";
  import LiveFixButton from "./LiveFixButton.svelte";
  import LiveMergeButton from "./LiveMergeButton.svelte";
  import { baseName, canTakePrompt, nextReasonId, prsToFix, readyToMerge } from "./liveWork.js";

  /**
   * The next steps a session's work offers: open a pull request for a
   * branch with unpushed commits, fix what its open pull requests need,
   * merge one that looks ready. Each types a prompt the server builds, so
   * they work only while the session is idle; otherwise they show why not.
   */
  interface Props {
    session: LiveSession;
    /** The pull request actions sit by their badges (LiveWorkChips
     * prActions): here only the others, and why none can be sent now. */
    prsInline?: boolean;
  }

  let { session, prsInline = false }: Props = $props();

  const work = $derived(session.work);
  const canSend = $derived(canTakePrompt(session));
  const actionState = $derived(liveNextActions.state(session.id));
  const unpushed = $derived(work?.unpushed ?? []);
  const toFix = $derived(prsToFix(work?.prs ?? []));
  const ready = $derived(readyToMerge(work?.prs ?? []));
  const several = $derived(toFix.length + ready.length > 1);
  const any = $derived(unpushed.length + toFix.length + ready.length > 0);
  const shown = $derived(unpushed.length > 0 || (!prsInline && toFix.length + ready.length > 0));
  const reasonId = $derived(nextReasonId(session.id));
  const errorId = $derived(`live-next-error-${session.id}`);

  function openPR(target: string) {
    void liveNextActions.send(session.id, "open_pr", target);
  }

  function label(target: string, idle: string): string {
    return actionState.done === actionKey("open_pr", target) ? m.live_action_sent() : idle;
  }
</script>

{#if any || actionState.error}
  <!-- Clicks on the actions act on the session, not on the card. -->
  <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
  <div class="live-next" onclick={(e) => e.stopPropagation()}>
    {#if any}
      {#if shown}
        <div class="live-next__buttons">
          {#each unpushed as ref (ref.path + ref.branch)}
            <Button
              size="sm"
              tone="success"
              disabled={!canSend || actionState.busy !== null}
              busy={actionState.busy === actionKey("open_pr", ref.path)}
              busyLabel={m.live_action_sending()}
              ariaDescribedby={canSend ? undefined : reasonId}
              title={m.live_next_open_pr_title({ branch: ref.branch ?? "", repo: ref.name })}
              onclick={() => openPR(ref.path)}
            >
              <GitPullRequestCreateIcon size="14" strokeWidth="2" aria-hidden="true" />
              {label(
                ref.path,
                unpushed.length > 1
                  ? m.live_next_open_pr_named({ repo: ref.name || baseName(ref.path) })
                  : m.live_next_open_pr(),
              )}
            </Button>
          {/each}
          {#if !prsInline}
            {#each toFix as { pr } (pr.url)}
              <LiveFixButton
                {session}
                {pr}
                named={several}
                describedBy={canSend ? undefined : reasonId}
              />
            {/each}
            {#each ready as pr (pr.url)}
              <LiveMergeButton
                {session}
                {pr}
                named={several}
                describedBy={canSend ? undefined : reasonId}
              />
            {/each}
          {/if}
        </div>
      {/if}
      {#if !canSend}
        <p id={reasonId} class="live-next__reason">{m.live_next_idle_only()}</p>
      {/if}
    {/if}
    {#if actionState.error}
      <p id={errorId} class="live-next__error" role="alert">{actionState.error}</p>
    {/if}
  </div>
{/if}

<style>
  .live-next {
    display: flex;
    flex-direction: column;
    gap: 4px;
    min-width: 0;
  }

  .live-next__buttons {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 6px;
  }

  .live-next__reason {
    margin: 0;
    font-size: 11px;
    color: var(--text-muted);
  }

  .live-next__error {
    margin: 0;
    font-size: 12px;
    line-height: 1.4;
    color: var(--accent-red-ink);
    overflow-wrap: anywhere;
  }
</style>
