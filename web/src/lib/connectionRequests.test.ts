import { describe, expect, it } from "vitest";
import { firstPageNote } from "./connectionRequests";

describe("what stands in front of Semper's page (DECISIONS 324)", () => {
  it("is said for a free ngrok address, and for no other", () => {
    for (const host of ["brave-otter.ngrok-free.app", "brave-otter.ngrok-free.dev"]) {
      expect(firstPageNote(`https://${host}/mcp/duet`)).toMatch(/^ngrok shows a warning page of its own first\. .*press Visit Site/);
    }
    for (const url of ["https://brave-otter.ngrok.app/mcp/duet", "https://brave-otter.trycloudflare.com/mcp/duet", "https://ngrok-free.app.stranger.example/mcp", ""]) {
      expect(firstPageNote(url)).toBeUndefined();
    }
  });
});
