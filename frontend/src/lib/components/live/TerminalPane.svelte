<script lang="ts">
  import "@xterm/xterm/css/xterm.css";
  import { Button } from "@kenn-io/kit-ui";
  import { FitAddon } from "@xterm/addon-fit";
  import { WebglAddon } from "@xterm/addon-webgl";
  import { Terminal } from "@xterm/xterm";
  import { untrack } from "svelte";
  import { m } from "../../i18n/index.js";
  import { connectTerminal, type TerminalFailure } from "../../live/terminalSocket.js";
  import { terminalFont, terminalTheme } from "./terminalTheme.js";

  /**
   * A built-in terminal, by id: xterm.js attached to the terminal's socket.
   * It knows nothing about where it shows: it fills its box, follows its
   * size, replays the kept output and then streams.
   */
  interface Props {
    id: string;
    /** The terminal's command ended (or the terminal closed).
     * `whileShown` is false when it had ended before this pane attached:
     * the pane then writes nothing, as an ended terminal never shows as if
     * it ran. */
    onEnded?: (whileShown: boolean) => void;
  }

  let { id, onEnded }: Props = $props();

  type Status = "connecting" | "attached" | "reconnecting" | "failed";
  let status: Status = $state("connecting");
  let failure: TerminalFailure = $state("unreachable");
  /** Tries the current connection again after it failed. */
  let retry: () => void = () => {};
  let box: HTMLDivElement | undefined = $state();

  /** Links a program marks (OSC 8) open in a new browser tab: web links
   * only. xterm's default asks with confirm(), which blocks the window. */
  function openLink(uri: string) {
    let url: URL;
    try {
      url = new URL(uri);
    } catch {
      return;
    }
    if (url.protocol !== "http:" && url.protocol !== "https:") return;
    window.open(url.href, "_blank", "noopener,noreferrer");
  }

  function endedLine(exitCode: number | null): string {
    const text = exitCode
      ? m.live_terminal_ended_line_code({ code: String(exitCode) })
      : m.live_terminal_ended_line();
    return `\r\n\x1b[2m[${text}]\x1b[0m\r\n`;
  }

  function mount(element: HTMLDivElement, terminalId: string): () => void {
    const term = new Terminal({
      theme: terminalTheme(),
      fontFamily: terminalFont(),
      fontSize: 13,
      scrollback: 10_000,
      cursorBlink: true,
      allowProposedApi: false,
      linkHandler: { activate: (_event, uri) => openLink(uri) },
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(element);
    // Draw on the GPU: the DOM renderer lags behind Claude Code's constant
    // redraws. Without WebGL, or when the GPU drops the context, xterm
    // falls back to the DOM renderer.
    try {
      const webgl = new WebglAddon();
      webgl.onContextLoss(() => webgl.dispose());
      term.loadAddon(webgl);
    } catch (err) {
      console.warn("WebGL terminal renderer unavailable:", err);
    }

    let disposed = false;
    /** The terminal ran when this pane attached. */
    let ran = false;
    let ended = false;
    /** It had ended before the pane attached: write nothing. */
    let discard = false;

    function end(exitCode: number | null) {
      if (ended) return;
      ended = true;
      term.options.disableStdin = true;
      if (ran) term.write(endedLine(exitCode));
      onEnded?.(ran);
    }

    // A hidden box measures 0: fitting it would squash the pty.
    const fitToBox = () => {
      if (element.clientWidth > 0 && element.clientHeight > 0) fit.fit();
    };

    const conn = connectTerminal({
      id: terminalId,
      onHello(info, first) {
        status = "attached";
        if (!first) return;
        if (info.exited) {
          discard = true;
          end(info.exit_code);
          return;
        }
        ran = true;
        term.focus();
      },
      onOutput(data) {
        if (!discard) term.write(data);
      },
      onExit(exitCode) {
        end(exitCode);
      },
      onDetached() {
        if (!ended) status = "reconnecting";
      },
      onClosed() {
        end(null);
      },
      onFailed(reason) {
        failure = reason;
        status = "failed";
      },
    });
    retry = () => {
      status = "connecting";
      conn.retry();
    };

    // Claude Code takes Esc + Return as a new line in its prompt; a
    // terminal sends a plain Return for Shift+Return. The keydown is
    // cancelled so no keypress follows with a Return of its own.
    term.attachCustomKeyEventHandler((event) => {
      if (
        event.key === "Enter" &&
        event.shiftKey &&
        !event.metaKey &&
        !event.ctrlKey &&
        !event.altKey
      ) {
        if (event.type === "keydown") {
          event.preventDefault();
          if (!ended) conn.input("\x1b\r");
        }
        return false;
      }
      return true;
    });
    const input = term.onData((data) => conn.input(data));
    const resized = term.onResize(({ cols, rows }) => conn.resize(cols, rows));
    fitToBox();
    conn.resize(term.cols, term.rows);

    let frame = 0;
    const observer =
      typeof ResizeObserver === "undefined"
        ? null
        : new ResizeObserver(() => {
            cancelAnimationFrame(frame);
            frame = requestAnimationFrame(() => {
              if (!disposed) fitToBox();
            });
          });
    observer?.observe(element);

    // The app's theme changes by a class or attribute on the root.
    const themeObserver = new MutationObserver(() => {
      term.options.theme = terminalTheme();
    });
    themeObserver.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ["class", "data-kit-theme"],
    });

    return () => {
      disposed = true;
      cancelAnimationFrame(frame);
      observer?.disconnect();
      themeObserver.disconnect();
      conn.dispose();
      input.dispose();
      resized.dispose();
      term.dispose();
    };
  }

  // The id as a value: a parent passing an expression (`id={view.id}`)
  // would otherwise rerun the effect, and reattach, whenever the object it
  // reads from changes.
  const terminalId = $derived(id);

  $effect(() => {
    const element = box;
    const current = terminalId;
    if (!element) return;
    status = "connecting";
    return untrack(() => mount(element, current));
  });
</script>

<!-- The padding is the wrapper's: the fit addon measures the box xterm is
     in, so padding there would be counted as room for text. -->
<div class="terminal-pane" role="region" aria-label={m.live_terminal_region()}>
  <div class="terminal-pane__box" bind:this={box}></div>
  {#if status === "failed"}
    <div class="terminal-pane__failed" role="alert">
      <span>
        {failure === "unauthorized"
          ? m.live_terminal_failed_unauthorized()
          : m.live_terminal_failed_unreachable()}
      </span>
      <Button size="sm" onclick={() => retry()}>{m.shared_retry()}</Button>
    </div>
  {:else if status !== "attached"}
    <p class="terminal-pane__status" role="status">
      {status === "reconnecting" ? m.live_terminal_reconnecting() : m.live_terminal_connecting()}
    </p>
  {/if}
</div>

<style>
  .terminal-pane {
    position: relative;
    flex: 1;
    min-height: 0;
    display: flex;
    padding: 6px 8px;
    background: var(--bg-inset);
  }

  .terminal-pane__box {
    flex: 1;
    min-width: 0;
    min-height: 0;
  }

  .terminal-pane__status {
    position: absolute;
    top: 8px;
    right: 12px;
    margin: 0;
    padding: 2px 8px;
    border-radius: var(--radius-sm);
    font-size: 11px;
    color: var(--text-muted);
    background: var(--bg-surface);
    pointer-events: none;
  }

  .terminal-pane__failed {
    position: absolute;
    top: 8px;
    right: 12px;
    left: 12px;
    display: flex;
    align-items: center;
    justify-content: flex-end;
    flex-wrap: wrap;
    gap: 8px;
    font-size: 12px;
    color: var(--accent-red-ink);
  }

  .terminal-pane__failed span {
    padding: 2px 8px;
    border-radius: var(--radius-sm);
    background: var(--bg-surface);
  }
</style>
