<script lang="ts">
  import { Button, type ButtonSize, type ButtonTone } from "@kenn-io/kit-ui";
  import type { Snippet } from "svelte";
  import { ChevronDownIcon, ChevronUpIcon } from "../../icons.js";

  /**
   * A button joined to an arrow that opens its options: the button runs the
   * action, the arrow shows or hides what the caller renders as the options.
   * Both halves share one outline and tone. The arrow stays usable while the
   * action is disabled, so the options can be read and changed meanwhile.
   */
  interface Props {
    tone?: ButtonTone;
    size?: ButtonSize;
    disabled?: boolean;
    busy?: boolean;
    busyLabel?: string;
    title?: string;
    ariaDescribedby?: string;
    onclick: () => void;
    /** The action's icon and label. */
    children: Snippet;
    /** Accessible name and tooltip of the arrow. */
    optionsLabel: string;
    optionsOpen: boolean;
    ontoggleoptions: () => void;
  }

  let {
    tone = "neutral",
    size = "sm",
    disabled = false,
    busy = false,
    busyLabel,
    title,
    ariaDescribedby,
    onclick,
    children,
    optionsLabel,
    optionsOpen,
    ontoggleoptions,
  }: Props = $props();

  let root: HTMLSpanElement;

  /** Moves focus to the arrow, as when the options close under focus. */
  export function focusOptions() {
    root.querySelector<HTMLButtonElement>(".split-button__options")?.focus();
  }
</script>

<span class="split-button" bind:this={root}>
  <Button
    class="split-button__action"
    {tone}
    {size}
    {disabled}
    {busy}
    {busyLabel}
    {title}
    {ariaDescribedby}
    {onclick}
  >
    {@render children()}
  </Button>
  <Button
    class="split-button__options"
    {tone}
    {size}
    title={optionsLabel}
    ariaLabel={optionsLabel}
    ariaExpanded={optionsOpen}
    onclick={ontoggleoptions}
  >
    {#if optionsOpen}
      <ChevronUpIcon size="14" strokeWidth="2" aria-hidden="true" />
    {:else}
      <ChevronDownIcon size="14" strokeWidth="2" aria-hidden="true" />
    {/if}
  </Button>
</span>

<style>
  .split-button {
    display: inline-flex;
  }

  /* The halves meet on one shared border: square inner corners, and the
   * arrow pulled over the action's end border. */
  .split-button :global(.split-button__action) {
    --kit-button-radius-end: 0;
  }

  .split-button :global(.split-button__options) {
    --kit-button-radius-start: 0;
    --kit-button-px: 4px;
    margin-inline-start: calc(-1 * var(--border-width, 1px));
  }

  /* A hovered or focused half draws its whole border above the other. */
  .split-button :global(.split-button__action:hover),
  .split-button :global(.split-button__options:hover),
  .split-button :global(.split-button__action:focus-visible),
  .split-button :global(.split-button__options:focus-visible) {
    position: relative;
    z-index: 1;
  }
</style>
