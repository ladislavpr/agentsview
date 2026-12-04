<script lang="ts">
  import type { LivelifecycleSummaryPhase, LiveSession } from "../../api/generated/index";
  import { m } from "../../i18n/index.js";
  import { liveSummaries, summaryOutdated } from "../../stores/liveSummaries.svelte.js";
  import { formatRelativeTime } from "../../utils/format.js";

  /** The model-written summary of a session, once one was made. */
  interface Props {
    session: LiveSession;
    /** The page clock; the summary's age refreshes when it ticks. */
    now: number;
  }

  let { session, now }: Props = $props();

  const summary = $derived(liveSummaries.summaries[session.id]);
  const outdated = $derived(summary ? summaryOutdated(summary, session.last_activity) : false);
  const age = $derived.by(() => {
    void now;
    return summary ? formatRelativeTime(summary.generated_at) : "";
  });

  function phaseLabel(phase: LivelifecycleSummaryPhase): string {
    switch (phase) {
      case "done":
        return m.live_summary_phase_done();
      case "in_progress":
        return m.live_summary_phase_in_progress();
      case "waiting_for_user":
        return m.live_summary_phase_waiting();
      case "blocked":
        return m.live_summary_phase_blocked();
    }
  }
</script>

{#if summary}
  <div
    class="live-summary"
    class:live-summary--outdated={outdated}
    title={outdated ? m.live_summary_outdated() : undefined}
  >
    <span class="live-summary__phase live-summary__phase--{summary.phase}">
      {phaseLabel(summary.phase)}
    </span>
    <span class="live-summary__text">{summary.text}</span>
    <span class="live-summary__age">
      {outdated ? m.live_summary_age_outdated({ age }) : m.live_summary_age({ age })}
    </span>
  </div>
{/if}

<style>
  .live-summary {
    display: flex;
    align-items: baseline;
    flex-wrap: wrap;
    gap: 4px 6px;
    padding: 6px 8px;
    border: 1px solid var(--border-muted);
    border-radius: var(--radius-md);
    background: var(--bg-inset);
    font-size: 12px;
    line-height: 1.45;
  }

  .live-summary--outdated {
    border-style: dashed;
  }

  .live-summary__phase {
    --phase: var(--accent-blue);
    flex-shrink: 0;
    padding: 1px 6px;
    border: 1px solid color-mix(in srgb, var(--phase) 40%, transparent);
    border-radius: var(--radius-sm);
    background: color-mix(in srgb, var(--phase) 10%, transparent);
    color: var(--accent-blue-ink);
    font-size: 10px;
    font-weight: 600;
  }

  .live-summary__phase--done {
    --phase: var(--accent-green);
    color: var(--accent-green-ink);
  }

  .live-summary__phase--waiting_for_user {
    --phase: var(--status-waiting);
    color: color-mix(in srgb, var(--status-waiting) 45%, var(--text-primary));
  }

  .live-summary__phase--blocked {
    --phase: var(--accent-red);
    color: var(--accent-red-ink);
  }

  .live-summary__text {
    flex: 1 1 200px;
    min-width: 0;
    color: var(--text-secondary);
    overflow-wrap: anywhere;
  }

  .live-summary__age {
    font-size: 10px;
    color: var(--text-muted);
    white-space: nowrap;
  }
</style>
