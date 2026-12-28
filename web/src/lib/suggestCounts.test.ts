import { afterEach, describe, expect, it } from "vitest";
import { countSend, readSuggestCounts, suggestCountWords } from "./suggestCounts";

afterEach(() => window.localStorage.clear());

describe("suggestion counts", () => {
  it("counts what was taken and what missed, only when suggestions were shown", () => {
    countSend([], ["hermes:blog"], 0);
    expect(readSuggestCounts()).toEqual({ sends: 0, taken: 0, missed: 0 });
    countSend(["hermes:blog", "hermes:inbox"], ["hermes:blog", "hermes:triage"], 1);
    expect(readSuggestCounts()).toEqual({ sends: 1, taken: 1, missed: 2 });
    expect(suggestCountWords(readSuggestCounts())).toBe("1 send with suggestions: 1 agent taken, 2 misses.");
  });

  it("reads bad storage as nothing counted", () => {
    window.localStorage.setItem("semper.suggestCounts", "{oops");
    expect(readSuggestCounts()).toEqual({ sends: 0, taken: 0, missed: 0 });
    expect(suggestCountWords(readSuggestCounts())).toBe("No sends with suggestions yet.");
  });
});
