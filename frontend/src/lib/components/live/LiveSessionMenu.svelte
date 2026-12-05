<script lang="ts">
  import {
    Button,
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
  import { liveLifecycle } from "../../stores/liveLifecycle.svelte.js";
  import { liveMeta } from "../../stores/liveMeta.svelte.js";
  import { hasTranscript } from "./liveView.js";
  import { cleanupRisk, workPlace } from "./liveWork.js";
  import LiveCleanupDialog from "./LiveCleanupDialog.svelte";

  /**
   * A live session's menu: edit its title, reattach a detached tmux
   * session, close it (end it and close its tab), end it and keep the tab,
   * or clean up its worktree (LiveCleanupDialog). The ending ones ask
   * first; what happened shows as a notice.
   */
  interface Props {
    session: LiveSession;
  }

  let { session }: Props = $props();

  let confirming: "close" | "kill" | "cleanup" | null = $state(null);
  const place = $derived(workPlace(session));
  const busy = $derived(liveLifecycle.busy(session.id) !== null);
  const canReattach = $derived(session.orphaned && !!session.terminal.tmux);

  function ask(kind: "close" | "kill" | "cleanup") {
    confirming = kind;
  }

  async function run(kind: "close" | "kill") {
    confirming = null;
    const outcome = await liveLifecycle.teardown(session.id, kind);
    if (outcome.ok) {
      showFlash(outcome.notice, { tone: "success" });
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
          confirm: m.live_close_confirm(),
        };
      case "kill":
        return {
          title: m.live_kill_title(),
          body: [m.live_kill_body()],
          confirm: m.live_kill_confirm(),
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
        <MenuItem tone="danger" onselect={() => ask("cleanup")}
          >{m.live_menu_cleanup()}</MenuItem
        >
      {/if}
    </MenuContent>
  </Menu>
  {#if confirming === "cleanup"}
    <LiveCleanupDialog
      sessionId={session.id}
      path={place?.path ?? session.cwd}
      branch={place?.branch ?? ""}
      risk={cleanupRisk(session)}
      onclose={() => (confirming = null)}
    />
  {:else if dialog}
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
      </div>
    </Modal>
  {/if}
</span>

{#snippet actions()}
  <Button onclick={() => (confirming = null)}>{m.live_cancel()}</Button>
  <Button
    tone="danger"
    surface="solid"
    onclick={() => {
      if (confirming === "close" || confirming === "kill") void run(confirming);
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
</style>
