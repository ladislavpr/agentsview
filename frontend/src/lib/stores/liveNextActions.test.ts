import { describe, expect, it } from "vite-plus/test";
import { ApiError } from "../api/runtime.js";
import { nextActionError } from "./liveNextActions.svelte.js";

describe("nextActionError", () => {
  it("asks the user to check a commit-all again when the changes moved on", () => {
    expect(
      nextActionError(new ApiError(409, "no longer the ones confirmed", "changed_files")),
    ).toBe("The uncommitted changes are no longer the ones you checked. Check them again.");
  });
});
