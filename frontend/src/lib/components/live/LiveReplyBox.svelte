<script lang="ts">
  import { IconButton, TextInput } from "@kenn-io/kit-ui";
  import type { LiveSession } from "../../api/generated/index";
  import { m } from "../../i18n/index.js";
  import { ArrowUpIcon } from "../../icons.js";
  import { liveControl } from "../../stores/liveControl.svelte.js";

  interface Props {
    session: LiveSession;
    /** The id of the element that shows the last failure, if any. */
    describedBy?: string;
  }

  let { session, describedBy }: Props = $props();

  const actionState = $derived(liveControl.state(session.id));

  let text = $state("");
  let input: HTMLInputElement | undefined = $state();

  // R on the keyboard asks for this session's reply box.
  $effect(() => {
    const request = liveControl.replyRequest;
    if (!request || request.id !== session.id || !input) return;
    input.focus();
    liveControl.replyRequest = null;
  });

  /** Types the reply into the session's terminal; Enter follows it there.
   * The field is one line: the server refuses control characters. */
  async function send() {
    const value = text.trim();
    if (!value || actionState.busy !== null) return;
    if (await liveControl.run(session.id, "reply", value)) text = "";
  }

  function onKey(event: KeyboardEvent) {
    if (event.isComposing) return;
    if (event.key === "Escape") {
      event.preventDefault();
      input?.blur();
    }
  }
</script>

<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_noninteractive_element_interactions -->
<form
  class="live-reply"
  onclick={(e) => e.stopPropagation()}
  onsubmit={(e) => {
    e.preventDefault();
    void send();
  }}
>
  <TextInput
    size="sm"
    block
    bind:value={text}
    bind:inputEl={input}
    placeholder={actionState.done === "reply" ? m.live_action_sent() : m.live_reply_placeholder()}
    ariaLabel={m.live_reply_label()}
    ariaDescribedby={describedBy}
    disabled={actionState.busy === "reply"}
    autocomplete="off"
    onkeydown={onKey}
  />
  <IconButton
    size="sm"
    type="submit"
    tone="info"
    ariaLabel={m.live_reply_send()}
    disabled={!text.trim() || actionState.busy !== null}
  >
    <ArrowUpIcon size="14" strokeWidth="2" aria-hidden="true" />
  </IconButton>
</form>

<style>
  .live-reply {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
    margin: 0;
  }
</style>
