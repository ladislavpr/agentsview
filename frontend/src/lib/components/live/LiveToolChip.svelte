<script lang="ts">
  import type { LiveToolUse } from "../../api/generated/index";
  import { m } from "../../i18n/index.js";
  import { TriangleAlertIcon } from "../../icons.js";

  interface Props {
    tool: LiveToolUse;
  }

  let { tool }: Props = $props();
</script>

<!-- One tool call: its name, a short summary of its input, and the risky
     patterns the server found in a Bash command. -->
<span class="live-tool" title={tool.description || undefined}>
  <span class="live-tool__name">{tool.name}</span>
  {#if tool.input}
    <span class="live-tool__input">{tool.input}</span>
  {/if}
  {#each tool.warnings as warning (warning)}
    <span class="live-tool__warning" title={m.live_tool_warning_title()}>
      <TriangleAlertIcon size="11" strokeWidth="2" aria-hidden="true" />
      {warning}
    </span>
  {/each}
</span>

<style>
  .live-tool {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
    max-width: 100%;
    font-family: var(--font-mono);
    font-size: 11px;
    line-height: 16px;
  }

  .live-tool__name {
    flex-shrink: 0;
    padding: 1px 6px;
    border-radius: var(--radius-sm);
    border: 1px solid color-mix(in srgb, var(--accent-purple) 30%, transparent);
    background: color-mix(in srgb, var(--accent-purple) 10%, transparent);
    color: var(--accent-purple-ink);
    font-weight: 500;
  }

  .live-tool__input {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: var(--text-secondary);
  }

  .live-tool__warning {
    flex-shrink: 0;
    display: inline-flex;
    align-items: center;
    gap: var(--space-2);
    color: var(--accent-orange-ink);
    font-family: var(--font-sans);
    font-weight: 600;
  }
</style>
