// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { createRawSnippet, flushSync, mount, unmount } from "svelte";
import SplitButton from "./SplitButton.svelte";

const label = createRawSnippet(() => ({ render: () => "<span>Fix PR</span>" }));

let component: ReturnType<typeof mount> | undefined;

afterEach(() => {
  if (component) unmount(component);
  component = undefined;
  document.body.innerHTML = "";
});

function render(props: { disabled?: boolean; optionsOpen?: boolean }) {
  const onclick = vi.fn();
  const ontoggleoptions = vi.fn();
  component = mount(SplitButton, {
    target: document.body,
    props: {
      onclick,
      ontoggleoptions,
      children: label,
      optionsLabel: "Choose what to fix",
      optionsOpen: false,
      ...props,
    },
  });
  flushSync();
  const [action, options] = [...document.querySelectorAll<HTMLButtonElement>("button")];
  return { onclick, ontoggleoptions, action: action!, options: options! };
}

describe("SplitButton", () => {
  it("runs the action from one half and toggles the options from the other", () => {
    const { onclick, ontoggleoptions, action, options } = render({});
    expect(options.getAttribute("aria-label")).toBe("Choose what to fix");
    expect(options.getAttribute("aria-expanded")).toBe("false");
    action.click();
    options.click();
    expect(onclick).toHaveBeenCalledOnce();
    expect(ontoggleoptions).toHaveBeenCalledOnce();
  });

  it("keeps the options usable while the action is disabled", () => {
    const { onclick, ontoggleoptions, action, options } = render({
      disabled: true,
      optionsOpen: true,
    });
    expect(action.disabled).toBe(true);
    expect(options.disabled).toBe(false);
    expect(options.getAttribute("aria-expanded")).toBe("true");
    options.click();
    expect(ontoggleoptions).toHaveBeenCalledOnce();
    expect(onclick).not.toHaveBeenCalled();
  });

  it("moves focus to the arrow on request", () => {
    const { action, options } = render({});
    action.focus();
    (component as unknown as { focusOptions: () => void }).focusOptions();
    expect(document.activeElement).toBe(options);
  });
});
