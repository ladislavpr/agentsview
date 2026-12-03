/**
 * The output of a built-in terminal, numbered by byte offset since the
 * terminal started. A pane gets it in chunks from the terminal socket: the
 * kept output from the offset it asked for, then live output, and again
 * from the offset it reached after each reattach. The feed passes on each
 * byte once: a chunk that repeats bytes already written is trimmed, and a
 * chunk past the end (the server's 1 MB ring dropped older output while the
 * pane was away) is taken as is.
 */
export interface TerminalFeed {
  /** The offset just after the last byte passed on; 0 before any. */
  readonly end: number;
  /** The part of `data`, which starts at offset `start`, not yet passed
   * on, or null when it holds nothing new. */
  take(start: number, data: Uint8Array): Uint8Array | null;
}

export function createTerminalFeed(): TerminalFeed {
  let end = 0;
  return {
    get end() {
      return end;
    },
    take(start, data) {
      const skip = Math.max(0, end - start);
      if (skip >= data.length) return null;
      end = start + data.length;
      return skip > 0 ? data.subarray(skip) : data;
    },
  };
}
