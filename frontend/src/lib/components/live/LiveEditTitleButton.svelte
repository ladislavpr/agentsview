<script lang="ts">
  import { IconButton } from "@kenn-io/kit-ui";
  import type { LiveSession } from "../../api/generated/index";
  import { m } from "../../i18n/index.js";
  import { PencilIcon } from "../../icons.js";
  import { liveMeta } from "../../stores/liveMeta.svelte.js";

  /**
   * The pen beside a live session's title: opens the title editor. When
   * the editor closes, focus comes back here, where the user left it. The
   * card or row shows it while its title is hovered or focused.
   */
  interface Props {
    session: LiveSession;
  }

  let { session }: Props = $props();

  let button: HTMLButtonElement | undefined;
  /** The editor open now was opened here. */
  let opened = false;
  const editing = $derived(liveMeta.editing === session.id);

  $effect(() => {
    if (editing || !opened) return;
    opened = false;
    // The editor's field took focus away with it; a click elsewhere since
    // put focus where the user wants it.
    const active = document.activeElement;
    if (active === null || active === document.body) button?.focus();
  });

  function edit(event: MouseEvent) {
    // Editing doesn't select the session, which would open its reply box.
    event.stopPropagation();
    opened = true;
    liveMeta.editing = session.id;
  }
</script>

<IconButton
  class="live-edit-title"
  size="sm"
  ariaLabel={m.live_edit_title()}
  onclick={edit}
  {@attach (el: HTMLButtonElement) => {
    button = el;
  }}
>
  <PencilIcon size="12" strokeWidth="2" aria-hidden="true" />
</IconButton>
