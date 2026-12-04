<script lang="ts">
  import { Button } from "@kenn-io/kit-ui";
  import type { LiveSession, LiveworkSessionPR } from "../../api/generated/index";
  import { m } from "../../i18n/index.js";
  import { actionKey, liveNextActions } from "../../stores/liveNextActions.svelte.js";
  import { GitMergeIcon } from "./liveIcons.js";
  import { canTakePrompt, MERGE_CONFIRM_MS, MERGE_MIN_CONFIRM_MS } from "./liveWork.js";

  /**
   * Asks the session to merge a pull request that looks ready. A merge
   * cannot be undone: the first click arms the button, a separate second
   * click within a few seconds sends.
   */
  interface Props {
    session: LiveSession;
    pr: LiveworkSessionPR;
    /** Name the pull request on the button: the card offers several. */
    named: boolean;
    describedBy?: string;
  }

  let { session, pr, named, describedBy }: Props = $props();

  const canSend = $derived(canTakePrompt(session));
  const actionState = $derived(liveNextActions.state(session.id));
  const key = $derived(actionKey("merge_pr", pr.url));
  let armedAt: number | null = $state(null);
  // A busy spell in between disarms it: a later single click never merges
  // after a gap the user did not see.
  const armed = $derived(armedAt !== null && canSend);

  $effect(() => {
    if (armedAt === null) return;
    const timer = setTimeout(() => (armedAt = null), MERGE_CONFIRM_MS);
    return () => clearTimeout(timer);
  });

  $effect(() => {
    if (!canSend) armedAt = null;
  });

  function click(event: MouseEvent) {
    if (!canSend) return;
    if (armedAt === null) {
      armedAt = Date.now();
      return;
    }
    if (event.detail > 1 || Date.now() - armedAt < MERGE_MIN_CONFIRM_MS) return;
    armedAt = null;
    void liveNextActions.send(session.id, "merge_pr", pr.url);
  }

  const text = $derived(
    actionState.done === key
      ? m.live_action_sent()
      : armed
        ? m.live_next_merge_confirm()
        : named
          ? m.live_next_merge_named({ label: pr.label })
          : m.live_next_merge(),
  );
</script>

<Button
  size="sm"
  tone="success"
  surface={armed ? "solid" : "outline"}
  disabled={!canSend || actionState.busy !== null}
  busy={actionState.busy === key}
  busyLabel={m.live_action_sending()}
  ariaDescribedby={describedBy}
  title={armed
    ? m.live_next_merge_armed_title({ label: pr.label })
    : m.live_next_merge_title({ label: pr.label })}
  onclick={click}
>
  <GitMergeIcon size="14" strokeWidth="2" aria-hidden="true" />
  {text}
</Button>
