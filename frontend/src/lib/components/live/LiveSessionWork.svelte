<script lang="ts">
  import { liveSessions } from "../../stores/live.svelte.js";
  import LiveWorkChips from "./LiveWorkChips.svelte";

  /** Agent Session Control: the work chips of a running session in the
   * session page's header (repo, branch, changes, pull requests). They
   * only show the work: a commit is asked for from the Live page, where a
   * failure shows on the card. */
  interface Props {
    sessionId: string;
  }

  let { sessionId }: Props = $props();

  const live = $derived(liveSessions.byId.get(sessionId));
</script>

{#if live?.work}
  <span class="live-session-work">
    <LiveWorkChips session={live} compact commitOnClick={false} />
  </span>
{/if}

<style>
  .live-session-work {
    display: inline-flex;
    align-items: center;
    min-width: 0;
  }
</style>
