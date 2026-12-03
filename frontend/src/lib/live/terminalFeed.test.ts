import { describe, expect, it } from "vite-plus/test";
import { createTerminalFeed } from "./terminalFeed.js";

const bytes = (text: string) => new TextEncoder().encode(text);
const text = (data: Uint8Array | null) => (data === null ? null : new TextDecoder().decode(data));

describe("terminal feed", () => {
  it("passes on contiguous chunks whole and tracks the end in bytes", () => {
    const feed = createTerminalFeed();
    expect(text(feed.take(0, bytes("ab")))).toBe("ab");
    // "é" is two bytes: the end counts bytes, not characters.
    expect(text(feed.take(2, bytes("é")))).toBe("é");
    expect(feed.end).toBe(4);
  });

  it("trims the bytes a chunk repeats and drops a chunk it already has", () => {
    const feed = createTerminalFeed();
    feed.take(0, bytes("abcde"));
    expect(text(feed.take(3, bytes("def")))).toBe("f");
    expect(feed.take(2, bytes("cd"))).toBeNull();
    expect(feed.end).toBe(6);
  });

  it("takes a chunk past the end whole when older output was dropped", () => {
    const feed = createTerminalFeed();
    feed.take(0, bytes("ab"));
    expect(text(feed.take(1000, bytes("xyz")))).toBe("xyz");
    expect(feed.end).toBe(1003);
  });

  it("starts at the first chunk's offset when the replay starts past zero", () => {
    const feed = createTerminalFeed();
    expect(text(feed.take(500, bytes("tail")))).toBe("tail");
    expect(feed.end).toBe(504);
  });
});
