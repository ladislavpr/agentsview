import type { ITheme } from "@xterm/xterm";

/** A CSS colour as xterm parses colours: hex or rgb(a). Theme tokens may
 * be any CSS colour, so a canvas normalizes them where one is available. */
function normalizeColor(value: string): string | undefined {
  if (!value) return undefined;
  if (/^(#[0-9a-f]{3,8}|rgba?\()/i.test(value)) return value;
  if (typeof CSS !== "undefined" && !CSS.supports("color", value)) return undefined;
  const ctx = canvasContext();
  if (!ctx) return undefined;
  ctx.fillStyle = value;
  return ctx.fillStyle;
}

let context: CanvasRenderingContext2D | null | undefined;

function canvasContext(): CanvasRenderingContext2D | null {
  if (context === undefined) {
    try {
      context = document.createElement("canvas").getContext("2d");
    } catch {
      context = null;
    }
  }
  return context;
}

/** A selection colour: the ink at a quarter opacity, when it is a hex. */
function translucent(color: string | undefined): string | undefined {
  return color && /^#[0-9a-f]{6}$/i.test(color) ? `${color}40` : undefined;
}

/**
 * xterm draws on a canvas, so it takes colours, not CSS variables: read the
 * app's theme tokens from the root element, as they are now (light, dark,
 * high contrast or a named theme).
 */
export function terminalTheme(root: Element = document.documentElement): ITheme {
  const style = getComputedStyle(root);
  const token = (name: string) => normalizeColor(style.getPropertyValue(name).trim());
  const ink = token("--text-primary");
  const background = token("--bg-inset");
  const red = token("--accent-red");
  const green = token("--accent-green");
  const amber = token("--accent-amber");
  const blue = token("--accent-blue");
  const purple = token("--accent-purple");
  const teal = token("--accent-teal");
  return {
    background,
    foreground: ink,
    cursor: ink,
    cursorAccent: background,
    selectionBackground: translucent(ink),
    black: token("--bg-surface"),
    brightBlack: token("--text-muted"),
    red,
    brightRed: red,
    green,
    brightGreen: green,
    yellow: amber,
    brightYellow: amber,
    blue,
    brightBlue: blue,
    magenta: purple,
    brightMagenta: purple,
    cyan: teal,
    brightCyan: teal,
    white: token("--text-secondary"),
    brightWhite: ink,
  };
}

/** The app's monospace font stack. */
export function terminalFont(root: Element = document.documentElement): string {
  return getComputedStyle(root).getPropertyValue("--font-mono").trim() || "monospace";
}
