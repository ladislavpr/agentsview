<script lang="ts">
  import { m } from "../../i18n/index.js";
  import { liveSessions } from "../../stores/live.svelte.js";
  import LiveStatusBadge from "./LiveStatusBadge.svelte";
  import { terminalLabel } from "./liveView.js";

  interface Props {
    sessionId: string;
  }

  let { sessionId }: Props = $props();

  // Renders only while the session runs; the session list keeps the live
  // store connected while a transcript is open.
  const live = $derived(liveSessions.byId.get(sessionId));
</script>

{#if live}
  <span
    class="live-session-badge"
    data-live-session={live.id}
    title={m.live_badge_title({ terminal: terminalLabel(live) })}
  >
    <LiveStatusBadge status={live.status} stale={live.stale} />
  </span>
{/if}

<style>
  .live-session-badge {
    display: inline-flex;
    align-items: center;
  }
</style>
