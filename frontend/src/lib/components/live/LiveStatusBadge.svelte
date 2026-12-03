<script lang="ts">
  import { StatusDot } from "@kenn-io/kit-ui";
  import type { LiveSessionStatus } from "../../api/generated/index";
  import { LIVE_SESSION_STATUS } from "../../stores/sessionStatus.svelte.js";
  import { liveStatusLabel } from "./liveView.js";

  interface Props {
    status: LiveSessionStatus;
    /** A stale session keeps its status but drops the tint and pulse. */
    stale?: boolean;
  }

  let { status, stale = false }: Props = $props();

  const label = $derived(liveStatusLabel(status));
</script>

<!-- The dot uses agentsview's status vocabulary, so a session reads the
     same here as in the sidebar; the label names the live status. -->
<span class="live-status live-status--{status}" class:live-status--stale={stale}>
  <span class="live-status__dot" aria-hidden="true">
    <StatusDot
      status={LIVE_SESSION_STATUS[status]}
      label=""
      size={8}
      animated={!stale && status === "working"}
    />
  </span>
  <span class="live-status__label">{label}</span>
</span>

<style>
  .live-status {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    padding: 2px 8px;
    border-radius: 999px;
    font-size: 11px;
    font-weight: 600;
    line-height: 16px;
    white-space: nowrap;
    color: var(--text-secondary);
    background: var(--bg-inset);
  }

  .live-status__dot {
    display: inline-flex;
    width: 10px;
    justify-content: center;
  }

  .live-status--working {
    color: var(--accent-green-ink);
    background: color-mix(in srgb, var(--accent-green) 12%, transparent);
  }

  .live-status--waiting {
    color: color-mix(in srgb, var(--status-waiting) 55%, var(--text-primary));
    background: color-mix(in srgb, var(--status-waiting) 14%, transparent);
  }

  .live-status--errored {
    color: var(--accent-red-ink);
    background: color-mix(in srgb, var(--accent-red) 12%, transparent);
  }

  .live-status--finished {
    color: var(--text-muted);
  }

  .live-status--stale {
    color: var(--text-muted);
    background: var(--bg-inset);
  }
</style>
