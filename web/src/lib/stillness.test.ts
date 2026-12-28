import { afterEach, describe, expect, it, vi } from "vitest";
import { watchStillness } from "./stillness";

// The lights move only in the window you use (DECISIONS 361).
describe("watchStillness", () => {
  let stop: () => void = () => {};
  afterEach(() => {
    stop();
    vi.restoreAllMocks();
    delete document.documentElement.dataset.away;
  });
  const away = () => "away" in document.documentElement.dataset;

  it("marks the page while another window has the focus, and takes the mark off when you come back", () => {
    const focus = vi.spyOn(document, "hasFocus").mockReturnValue(true);
    stop = watchStillness();
    expect(away()).toBe(false);
    focus.mockReturnValue(false);
    window.dispatchEvent(new Event("blur"));
    expect(away()).toBe(true);
    focus.mockReturnValue(true);
    window.dispatchEvent(new Event("focus"));
    expect(away()).toBe(false);
  });

  it("starts still in a window that opens behind others", () => {
    vi.spyOn(document, "hasFocus").mockReturnValue(false);
    stop = watchStillness();
    expect(away()).toBe(true);
  });
});
