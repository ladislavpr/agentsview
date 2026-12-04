<script lang="ts">
  import {
    Button,
    Checkbox,
    Menu,
    MenuContent,
    MenuItem,
    MenuSeparator,
    MenuTrigger,
    Modal,
    showFlash,
  } from "@kenn-io/kit-ui";
  import type { LiveSession } from "../../api/generated/index";
  import { m } from "../../i18n/index.js";
  import { EllipsisIcon } from "../../icons.js";
  import {
    liveLifecycle,
    type CleanupConflict,
    type Teardown,
  } from "../../stores/liveLifecycle.svelte.js";
  import { liveMeta } from "../../stores/liveMeta.svelte.js";
  import { hasTranscript } from "./liveView.js";
  import { formatCount } from "../../utils/format.js";
  import { cleanupRisk, workPlace, type WorkAtRisk } from "./liveWork.js";

  /**
   * A live session's menu: edit its title, reattach a detached tmux
   * session, close it (end it and close its tab), end it and keep the tab,
   * or clean up its worktree. The ending ones ask first; what happened
   * shows as a notice. A clean-up that would lose work names it and asks
   * the user to tick that they accept the loss before it runs. The server
   * checks again: when it finds work to lose, or a worktree other than the
   * one the dialog showed, the dialog opens again with what it found.
   */
  interface Props {
    session: LiveSession;
  }

  let { session }: Props = $props();

  let confirming: Teardown | null = $state(null);
  /** What the clean-up dialog warns it loses: as the snapshot showed it
   * when the dialog opened, or as the server counted it when it refused. */
  let risk: WorkAtRisk | null = $state(null);
  /** The user ticked that the work at risk may be lost. */
  let acceptedLoss = $state(false);
  /** The worktree the clean-up dialog names, sent as the folder the user
   * confirmed removing. */
  let cleanupPath = $state("");
  /** The server answered that the session's worktree is now another one:
   * the dialog names that one instead. */
  let pathChanged = $state(false);
  const place = $derived(workPlace(session));
  const busy = $derived(liveLifecycle.busy(session.id) !== null);
  const canReattach = $derived(session.orphaned && !!session.terminal.tmux);

  function ask(kind: Teardown) {
    acceptedLoss = false;
    confirming = kind;
  }

  function askCleanup() {
    risk = cleanupRisk(session);
    cleanupPath = place?.path ?? session.cwd;
    pathChanged = false;
    ask("cleanup");
  }

  /** Opens the clean-up dialog again on what the server found. A changed
   * worktree drops the risk the dialog showed for the old one: the server
   * checks the new one before it removes anything. */
  function askCleanupAgain(conflict: CleanupConflict) {
    if (conflict.kind === "would_lose_work") {
      risk = {
        uncommitted: conflict.uncommitted,
        unpushed: [],
        unpushedCommits: conflict.unpushedCommits,
      };
    } else {
      risk = null;
      cleanupPath = conflict.path;
      pathChanged = true;
    }
    ask("cleanup");
  }

  function riskLines(at: WorkAtRisk): string[] {
    return [
      ...(at.uncommitted > 0
        ? [
            m.live_cleanup_risk_uncommitted({
              count: at.uncommitted,
              countLabel: formatCount(at.uncommitted),
            }),
          ]
        : []),
      ...at.unpushed.map((branch) => m.live_cleanup_risk_unpushed({ branch })),
      ...(at.unpushedCommits
        ? [
            m.live_cleanup_risk_unpushed_commits({
              count: at.unpushedCommits,
              countLabel: formatCount(at.unpushedCommits),
            }),
          ]
        : []),
    ];
  }

  async function run(kind: Teardown) {
    confirming = null;
    const outcome = await liveLifecycle.teardown(
      session.id,
      kind,
      kind === "cleanup"
        ? { expected_path: cleanupPath, force: acceptedLoss && risk !== null }
        : undefined,
    );
    if (outcome.ok) {
      showFlash(outcome.notice, { tone: "success" });
      return;
    }
    if (outcome.conflict) {
      askCleanupAgain(outcome.conflict);
      return;
    }
    // A close that failed may still end the session when its tab stays.
    const action =
      kind === "close" && outcome.status !== 404
        ? { label: m.live_close_failed_kill(), onclick: () => ask("kill") }
        : undefined;
    showFlash(outcome.error, { tone: "danger", durationMs: 8000, action });
  }

  async function reattach() {
    const error = await liveLifecycle.reattach(session.id);
    if (error) showFlash(error, { tone: "danger", durationMs: 8000 });
    else showFlash(m.live_reattach_done(), { tone: "success" });
  }

  const dialog = $derived.by(() => {
    switch (confirming) {
      case "close":
        return {
          title: m.live_close_title(),
          body: [
            m.live_close_body(),
            ...(session.status === "working" ? [m.live_close_body_working()] : []),
          ],
          risk: [],
          confirm: m.live_close_confirm(),
        };
      case "kill":
        return {
          title: m.live_kill_title(),
          body: [m.live_kill_body()],
          risk: [],
          confirm: m.live_kill_confirm(),
        };
      case "cleanup":
        return {
          title: m.live_cleanup_title(),
          body: pathChanged
            ? [m.live_cleanup_path_changed(), m.live_cleanup_body({ path: cleanupPath })]
            : [
                m.live_cleanup_body({ path: cleanupPath }),
                ...(place?.branch ? [m.live_cleanup_branch({ branch: place.branch })] : []),
              ],
          risk: risk ? riskLines(risk) : [],
          confirm: risk ? m.live_cleanup_confirm_risky() : m.live_cleanup_confirm(),
        };
      default:
        return null;
    }
  });
</script>

<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
<span class="live-menu" onclick={(e) => e.stopPropagation()}>
  <Menu align="end">
    <MenuTrigger ariaLabel={m.live_menu_label()} title={m.live_menu_label()} disabled={busy}>
      <EllipsisIcon size="14" strokeWidth="2" aria-hidden="true" />
    </MenuTrigger>
    <MenuContent ariaLabel={m.live_menu_label()}>
      {#if hasTranscript(session)}
        <MenuItem onselect={() => (liveMeta.editing = session.id)}>{m.live_menu_edit()}</MenuItem>
      {/if}
      {#if canReattach}
        <MenuItem onselect={() => void reattach()}>{m.live_menu_reattach()}</MenuItem>
      {/if}
      {#if hasTranscript(session) || canReattach}
        <MenuSeparator />
      {/if}
      <MenuItem tone="danger" onselect={() => ask("close")}>{m.live_menu_close()}</MenuItem>
      <MenuItem tone="danger" onselect={() => ask("kill")}>{m.live_menu_kill()}</MenuItem>
      {#if place?.worktreeOf}
        <MenuItem tone="danger" onselect={askCleanup}
          >{m.live_menu_cleanup()}</MenuItem
        >
      {/if}
    </MenuContent>
  </Menu>
  {#if dialog}
    <Modal
      title={dialog.title}
      tone="danger"
      width="440px"
      closeLabel={m.live_cancel()}
      onclose={() => (confirming = null)}
      footer={actions}
    >
      <div class="live-confirm" data-live-confirm={confirming}>
        {#each dialog.body as line, i (i)}
          <p>{line}</p>
        {/each}
        {#if dialog.risk.length > 0}
          <div class="live-confirm__risk" role="alert">
            {#each dialog.risk as line, i (i)}
              <p>{line}</p>
            {/each}
          </div>
          <Checkbox bind:checked={acceptedLoss} label={m.live_cleanup_risk_ack()} />
        {/if}
      </div>
    </Modal>
  {/if}
</span>

{#snippet actions()}
  <Button onclick={() => (confirming = null)}>{m.live_cancel()}</Button>
  <Button
    tone="danger"
    surface="solid"
    disabled={(dialog?.risk.length ?? 0) > 0 && !acceptedLoss}
    onclick={() => {
      if (confirming) void run(confirming);
    }}>{dialog?.confirm}</Button
  >
{/snippet}

<style>
  .live-menu {
    display: inline-flex;
  }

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
