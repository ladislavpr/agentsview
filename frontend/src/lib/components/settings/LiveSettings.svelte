<script lang="ts">
  import { Toggle } from "@kenn-io/kit-ui";
  import { onMount } from "svelte";
  import { m } from "../../i18n/index.js";
  import { liveNotifyBridge } from "../../stores/liveNotifier.svelte.js";
  import { livePrefs, type LivePrefs } from "../../stores/livePrefs.svelte.js";
  import type { NotifyPermission } from "../live/notifyBridge.js";
  import LiveServerSettings from "./LiveServerSettings.svelte";

  // Agent Session Control: the preferences above the server's settings
  // live in this browser's localStorage (stores/livePrefs.svelte.ts), not
  // in config.toml; LiveServerSettings holds the server's [live] table.

  let permission: NotifyPermission = $state("granted");

  onMount(() => {
    void liveNotifyBridge()
      .permission()
      .then((p) => (permission = p));
  });

  async function setNotifications(on: boolean) {
    livePrefs.set("notifications", on);
    // Turning them on is the user gesture browsers want before they ask.
    if (on) {
      const bridge = liveNotifyBridge();
      await bridge.request().catch(() => false);
      permission = await bridge.permission();
    }
  }

  const prefs = $derived(livePrefs.current);
</script>

{#snippet row(key: keyof LivePrefs, label: string, onchange?: (on: boolean) => void)}
  <div class="setting-row">
    <span class="setting-label">{label}</span>
    <Toggle
      checked={prefs[key]}
      ariaLabel={label}
      onchange={onchange ?? ((on) => livePrefs.set(key, on))}
    >
      {prefs[key] ? m.appearance_on() : m.appearance_off()}
    </Toggle>
  </div>
{/snippet}

<div class="live-settings">
  {@render row("notifications", m.settings_live_notifications(), setNotifications)}
  {#if prefs.notifications && (permission === "denied" || permission === "unsupported")}
    <p class="setting-hint" role="status">
      {permission === "denied"
        ? m.settings_live_notifications_blocked()
        : m.settings_live_notifications_unsupported()}
    </p>
  {/if}
  {@render row("alwaysNotify", m.settings_live_always_notify())}
  {@render row("sound", m.settings_live_sound())}
  {@render row("showHints", m.settings_live_hints())}
  <p class="setting-hint">{m.settings_live_local_note()}</p>
  <LiveServerSettings />
</div>

<style>
  .live-settings {
    display: flex;
    flex-direction: column;
    gap: 12px;
  }

  .setting-hint {
    margin: 0;
    font-size: 12px;
    color: var(--text-muted);
  }
</style>
