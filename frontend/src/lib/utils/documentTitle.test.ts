import { describe, expect, it } from "vite-plus/test";
import type { Route } from "../stores/router.svelte.js";
import { documentTitle } from "./documentTitle.js";

const base = { route: "sessions" as const, needsAuth: false };

describe("documentTitle", () => {
  it.each<[Route, string]>([
    ["sessions", "Sessions · Agent Session Control"],
    ["usage", "Usage · Agent Session Control"],
    ["token-usage", "Usage · Agent Session Control"],
    ["activity", "Activity · Agent Session Control"],
    ["recall", "Recall · Agent Session Control"],
    ["quality", "Quality · Agent Session Control"],
    ["friction", "Friction Log · Agent Session Control"],
    ["pinned", "Pinned · Agent Session Control"],
    ["trash", "Trash · Agent Session Control"],
    ["recent-edits", "Recent Edits · Agent Session Control"],
    ["data", "Data · Agent Session Control"],
    ["settings", "Settings · Agent Session Control"],
  ])("names the %s route", (route, expected) => {
    expect(documentTitle({ route, needsAuth: false, sessionId: null })).toBe(expected);
  });

  it.each([
    ["foobar", "Session (bf9cf968) · Agent Session Control"],
    ["é", "Session (1e9de8c1) · Agent Session Control"],
    ["hostA~abc", "Session (8e9ac634) · Agent Session Control"],
    ["hostB~abc", "Session (4376abb5) · Agent Session Control"],
    ["codebuff:project-a:2026-01-01T00:00:00.000Z", "Session (11ff51a8) · Agent Session Control"],
    ["codebuff:project-a:2026-01-02T00:00:00.000Z", "Session (b0f40315) · Agent Session Control"],
  ])("fingerprints the complete route session ID %s", (sessionId, expected) => {
    expect(documentTitle({ ...base, sessionId })).toBe(expected);
  });

  it("names the sign-in screen while leaving settings accessible", () => {
    expect(documentTitle({ route: "activity", needsAuth: true, sessionId: null })).toBe(
      "Authentication required · Agent Session Control",
    );
    expect(documentTitle({ route: "settings", needsAuth: true, sessionId: null })).toBe(
      "Settings · Agent Session Control",
    );
    expect(documentTitle({ route: "activity", needsAuth: false, sessionId: null })).toBe(
      "Activity · Agent Session Control",
    );
  });
});
