<script lang="ts">
  import { Button, Checkbox } from "@kenn-io/kit-ui";
  import { tick } from "svelte";
  import type { LiveSession, LiveworkSessionPR } from "../../api/generated/index";
  import { m } from "../../i18n/index.js";
  import { WrenchIcon } from "../../icons.js";
  import { actionKey, liveNextActions } from "../../stores/liveNextActions.svelte.js";
  import { formatCount } from "../../utils/format.js";
  import SplitButton from "../shared/SplitButton.svelte";
  import { canTakePrompt, fixText } from "./liveWork.js";

  /**
   * Asks the session to fix what a pull request needs. A click asks for
   * every fix that is checked: all of them, unless some were unchecked in
   * the list its arrow opens.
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
  let open = $state(false);
  // Unchecked fix kinds: a fix the pull request needs later starts checked.
  let skipped: string[] = $state([]);
  const chosen = $derived(pr.fixes.filter((fix) => !skipped.includes(fix.kind)));
  // Red while a blocking fix is among the ones to ask for.
  const blocking = $derived(chosen.some((fix) => fix.blocking));
  let split: SplitButton;
  let list: HTMLDivElement | undefined = $state();

  function toggle(kind: string) {
    skipped = skipped.includes(kind) ? skipped.filter((k) => k !== kind) : [...skipped, kind];
  }

  async function send() {
    if (chosen.length === 0) return;
    // Every fix needed: no list, so a fix that turns up meanwhile is asked
    // for too.
    const kinds = chosen.length === pr.fixes.length ? undefined : chosen.map((fix) => fix.kind);
    if (await liveNextActions.send(session.id, "fix_pr", pr.url, { fixes: kinds })) {
      // The list goes: focus in it moves to the arrow, not to the page.
      const focusInList = list?.contains(document.activeElement) ?? false;
      open = false;
      skipped = [];
      if (focusInList) {
        await tick();
        split.focusOptions();
      }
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

<SplitButton
  bind:this={split}
  tone={blocking ? "danger" : "neutral"}
  {disabled}
  busy={actionState.busy === key}
  busyLabel={m.live_action_sending()}
  ariaDescribedby={describedBy}
  {title}
  onclick={() => void send()}
  optionsLabel={m.live_fix_choose({ label: pr.label })}
  optionsOpen={open}
  ontoggleoptions={() => (open = !open)}
>
  <WrenchIcon size="14" strokeWidth="2" aria-hidden="true" />
  {text}
</SplitButton>
{#if open}
  <div class="live-fix__list" bind:this={list}>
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
