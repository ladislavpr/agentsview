// @vitest-environment jsdom
/** Live view translations are compiled for every supported application locale. */
import { afterEach, describe, expect, it } from "vite-plus/test";
import en from "../../../messages/live/en.json";
import zhCN from "../../../messages/live/zh-CN.json";
import zhTW from "../../../messages/live/zh-TW.json";
import ko from "../../../messages/live/ko.json";
import fr from "../../../messages/live/fr.json";
import ja from "../../../messages/live/ja.json";
import az from "../../../messages/live/az.json";
import es from "../../../messages/live/es.json";
import baseEn from "../../../messages/en.json";
import findEn from "../../../messages/find/en.json";
import { m, setLocale, type SupportedLocale } from "./index.js";

const catalogs = { en, "zh-CN": zhCN, "zh-TW": zhTW, ko, fr, ja, az, es };
afterEach(() => setLocale("en"));

describe("live message catalogs", () => {
  it("has identical keys in all locales without overriding other catalogs", () => {
    const keys = Object.keys(en).sort();
    for (const catalog of Object.values(catalogs))
      expect(Object.keys(catalog).sort()).toEqual(keys);
    for (const key of keys) {
      expect(Object.hasOwn(baseEn, key)).toBe(false);
      expect(Object.hasOwn(findEn, key)).toBe(false);
    }
  });

  it.each(Object.entries(catalogs))("compiles the Live copy for %s", (locale, catalog) => {
    setLocale(locale as SupportedLocale);
    expect(m.live_nav_tab()).toBe(catalog.live_nav_tab);
    expect(m.live_terminal_title({ terminal: "kitty" })).toBe(
      catalog.live_terminal_title.replace("{terminal}", "kitty"),
    );
  });
});
