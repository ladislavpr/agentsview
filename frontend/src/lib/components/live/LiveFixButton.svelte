<script lang="ts">
  import { Button, Checkbox, IconButton } from "@kenn-io/kit-ui";
  import type { LiveSession, LiveworkSessionPR } from "../../api/generated/index";
  import { m } from "../../i18n/index.js";
  import { ChevronDownIcon, ChevronUpIcon, WrenchIcon } from "../../icons.js";
  import { actionKey, liveNextActions } from "../../stores/liveNextActions.svelte.js";
  import { formatCount } from "../../utils/format.js";
  import { canTakePrompt, fixText } from "./liveWork.js";

  /**
   * Asks the session to fix what a pull request needs. A click asks for
   * every fix that is checked: all of them, unless some were unchecked in
   * the list the arrow next to it opens.
   */
  interface Props {
    session: LiveSession;
    pr: LiveworkSessionPR;
    /** Name the pull request on the button: it does not sit by its badge. */
    named: boolean;
    describedBy?: string;
  }

  let { session, pr, named, describedBy }: Props = $props();

  const canSend = $derived(canTakePrompt(session));
  const actionState = $derived(liveNextActions.state(session.id));
  const key = $derived(actionKey("fix_pr", pr.url));
  const listId = $derived(`live-fix-${session.id}-${pr.url}`);
  let open = $state(false);
  // Unchecked fix kinds: a fix the pull request needs later starts checked.
  let skipped: string[] = $state([]);
  const chosen = $derived(pr.fixes.filter((fix) => !skipped.includes(fix.kind)));
  const blocking = $derived(pr.fixes.some((fix) => fix.blocking));

  function toggle(kind: string) {
    skipped = skipped.includes(kind) ? skipped.filter((k) => k !== kind) : [...skipped, kind];
  }

  async function send() {
    if (chosen.length === 0) return;
    // Every fix needed: no list, so a fix that turns up meanwhile is asked
    // for too.
    const kinds = chosen.length === pr.fixes.length ? undefined : chosen.map((fix) => fix.kind);
    if (await liveNextActions.send(session.id, "fix_pr", pr.url, kinds)) {
      open = false;
      skipped = [];
    }
  }

  const title = $derived(
    m.live_next_fix_title({
      label: pr.label,
      fixes: chosen
        .map((fix) =>
          m.live_fix_item({
            fix: fixText(fix),
            kind: fix.blocking ? m.live_fix_blocking() : m.live_fix_attention(),
          }),
        )
        .join("; "),
    }),
  );
  const text = $derived(
    actionState.done === key
      ? m.live_action_sent()
      : named
        ? m.live_next_fix_pr_named({ label: pr.label })
        : m.live_next_fix_pr(),
  );
  const disabled = $derived(!canSend || actionState.busy !== null || chosen.length === 0);
</script>

<span class="live-fix">
  <Button
    size="sm"
    tone={blocking ? "danger" : "neutral"}
    {disabled}
    busy={actionState.busy === key}
    busyLabel={m.live_action_sending()}
    ariaDescribedby={describedBy}
    {title}
    onclick={() => void send()}
  >
    <WrenchIcon size="14" strokeWidth="2" aria-hidden="true" />
    {text}
  </Button>
  <IconButton
    size="sm"
    ariaLabel={m.live_fix_choose()}
    ariaExpanded={open}
    ariaControls={listId}
    onclick={() => (open = !open)}
  >
    {#if open}
      <ChevronUpIcon size="14" strokeWidth="2" aria-hidden="true" />
    {:else}
      <ChevronDownIcon size="14" strokeWidth="2" aria-hidden="true" />
    {/if}
  </IconButton>
</span>
{#if open}
  <div class="live-fix__list" id={listId}>
    {#each pr.fixes as fix (fix.kind)}
      <Checkbox
        checked={!skipped.includes(fix.kind)}
        label={fixText(fix)}
        onchange={() => toggle(fix.kind)}
      />
    {/each}
    <Button
      size="sm"
      tone={blocking ? "danger" : "neutral"}
      {disabled}
      ariaDescribedby={describedBy}
      onclick={() => void send()}
    >
      {m.live_fix_send_chosen({
        chosen: formatCount(chosen.length),
        total: formatCount(pr.fixes.length),
      })}
    </Button>
  </div>
{/if}

<style>
  /* The button and its arrow sit together. */
  .live-fix {
    display: inline-flex;
    align-items: center;
    gap: 2px;
  }

  /* On its own line under the badges and buttons. */
  .live-fix__list {
    flex-basis: 100%;
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 6px;
    padding: 8px;
    border: 1px solid var(--border-muted);
    border-radius: var(--radius-md);
    background: var(--bg-inset);
    font-size: 12px;
  }
</style>
