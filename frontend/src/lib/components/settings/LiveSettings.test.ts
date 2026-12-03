// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vite-plus/test";

let teardown: (() => void) | undefined;
let flush: () => void = () => {};

/** Mounts the panel from fresh modules, as a page load would: the stored
 * preferences are read again. */
async function render() {
  vi.resetModules();
  const svelte = await import("svelte");
  const { default: LiveSettings } = await import("./LiveSettings.svelte");
  const component = svelte.mount(LiveSettings, { target: document.body });
  flush = svelte.flushSync;
  flush();
  teardown = () => {
    svelte.unmount(component);
    document.body.innerHTML = "";
  };
}

function toggle(label: string): HTMLInputElement {
  const input = document.querySelector<HTMLInputElement>(`input[aria-label="${label}"]`);
  if (!input) throw new Error(`no switch ${label}`);
  return input;
}

afterEach(() => {
  teardown?.();
  teardown = undefined;
  localStorage.clear();
});
describe("LiveSettings", () => {
  it("starts with notifications, sound and hints on, always notify off", async () => {
    await render();
    expect(toggle("Notify when a session needs you or finishes a turn").checked).toBe(true);
    expect(toggle("Play a sound").checked).toBe(true);
    expect(toggle("Show keyboard shortcuts").checked).toBe(true);
    expect(toggle("Notify also while this window is in front").checked).toBe(false);
  });

  it("keeps a changed preference across a reload", async () => {
    await render();
    toggle("Play a sound").click();
    flush();
    expect(toggle("Play a sound").checked).toBe(false);
    teardown!();

    await render();
    expect(toggle("Play a sound").checked).toBe(false);
    expect(toggle("Show keyboard shortcuts").checked).toBe(true);
  });

  it("falls back to the defaults when the stored value is unreadable", async () => {
    localStorage.setItem("agentsview-live-prefs", "{not json");
    await render();
    expect(toggle("Play a sound").checked).toBe(true);
  });
});
