// @ts-ignore -- @types/node is not in devDependencies; harmless at runtime.
import { readdirSync, readFileSync } from "node:fs";
// @ts-ignore -- @types/node is not in devDependencies; harmless at runtime.
import { relative, resolve } from "node:path";
import { describe, expect, it } from "vite-plus/test";

// This fork ships as "Agent Session Control". Upstream merges keep adding
// copy that names the upstream product; this guard catches it in the places
// users see: message catalogues, Svelte components, app source, index.html.

const PRODUCT_NAME = "Agent Session Control";
const UPSTREAM_NAME = /AgentsView|Agentsview|Agents View/g;

// Message keys that must keep the upstream name: the About attribution.
const ALLOWED_MESSAGE_KEYS = new Set(["about_attribution"]);
// Source text that may contain the upstream name: the attribution line and
// HTTP header names, which are API identifiers shared with the Go backend.
const ALLOWED_SOURCE_TEXT = ["Based on AgentsView by Kenn Software LLC", "X-AgentsView-"];

const frontendRoot = resolve(
  // @ts-ignore -- import.meta.dirname is Node 20.11+, in the supported range.
  import.meta.dirname,
  "../..",
);

function filesUnder(dir: string, keep: (name: string) => boolean): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
    const path = `${dir}/${entry.name}`;
    if (entry.isDirectory()) {
      // Generated Paraglide output repeats the catalogues.
      return entry.name === "paraglide" ? [] : filesUnder(path, keep);
    }
    return entry.isFile() && keep(entry.name) ? [path] : [];
  });
}

// Blank out comments, keeping newlines so line numbers still match.
function withoutComments(source: string): string {
  const blank = (text: string) => text.replace(/[^\n]/g, " ");
  return source
    .replace(/<!--[\s\S]*?-->/g, blank)
    .replace(/\/\*[\s\S]*?\*\//g, blank)
    .replace(
      /(^|[^:])(\/\/[^\n]*)/g,
      (_, before: string, comment: string) => before + blank(comment),
    );
}

function withoutAllowedText(source: string): string {
  return ALLOWED_SOURCE_TEXT.reduce(
    (text, allowed) => text.split(allowed).join(" ".repeat(allowed.length)),
    source,
  );
}

function sourceOffenders(path: string): string[] {
  const lines = withoutAllowedText(withoutComments(readFileSync(path, "utf8"))).split("\n");
  return lines.flatMap((line, index) =>
    Array.from(
      line.matchAll(UPSTREAM_NAME),
      (match) => `${relative(frontendRoot, path)}:${index + 1}: "${match[0]}"`,
    ),
  );
}

function messageOffenders(path: string): string[] {
  const raw = readFileSync(path, "utf8");
  const lines = raw.split("\n");
  const catalogue = JSON.parse(raw) as Record<string, unknown>;
  return Object.entries(catalogue).flatMap(([key, value]) => {
    if (ALLOWED_MESSAGE_KEYS.has(key)) return [];
    const text = JSON.stringify(value);
    if (!text.match(UPSTREAM_NAME)) return [];
    const line = lines.findIndex((l) => l.includes(`"${key}"`)) + 1;
    return [`${relative(frontendRoot, path)}:${line}: key "${key}"`];
  });
}

function failureMessage(offenders: string[]): string {
  return (
    `Upstream product name found in user-visible text. Use "${PRODUCT_NAME}" instead ` +
    `(only the About attribution may name AgentsView):\n${offenders.join("\n")}`
  );
}

describe("fork branding", () => {
  it("keeps the upstream product name out of the message catalogues", () => {
    const offenders = filesUnder(`${frontendRoot}/messages`, (name) =>
      name.endsWith(".json"),
    ).flatMap(messageOffenders);
    expect(offenders, failureMessage(offenders)).toEqual([]);
  });

  it("keeps the upstream product name out of components, app source, and index.html", () => {
    const files = [
      ...filesUnder(
        `${frontendRoot}/src`,
        (name) => name.endsWith(".svelte") || (name.endsWith(".ts") && !name.endsWith(".test.ts")),
      ),
      `${frontendRoot}/index.html`,
    ];
    const offenders = files.flatMap(sourceOffenders);
    expect(offenders, failureMessage(offenders)).toEqual([]);
  });

  it("keeps the attribution to the upstream project in every locale", () => {
    const settings = JSON.parse(
      readFileSync(`${frontendRoot}/project.inlang/settings.json`, "utf8"),
    ) as { locales: string[] };
    const missing = settings.locales.filter((locale) => {
      const path = `${frontendRoot}/messages/${locale}.json`;
      const catalogue = JSON.parse(readFileSync(path, "utf8")) as Record<string, unknown>;
      const attribution = catalogue.about_attribution;
      return typeof attribution !== "string" || !attribution.includes("AgentsView");
    });
    expect(missing).toEqual([]);
  });
});
