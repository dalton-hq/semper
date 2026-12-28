import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { LAST_LOOK_KEY, MIN_AWAY_MS, lastLook, markAway, markBack } from "./lastLook";

const now = new Date("2026-11-16T08:45:00Z");
const ago = (ms: number) => new Date(now.getTime() - ms);
const H = 3_600_000;

describe("when this browser last looked (Ask Semper's overnight)", () => {
  beforeEach(() => window.localStorage.clear());
  afterEach(() => window.localStorage.clear());

  it("knows nothing on a first visit, so the daemon's 12 h stands", () => {
    markBack(now);
    expect(lastLook(now)).toBeUndefined();
  });

  it("is when you went away, once you are back", () => {
    markAway(ago(11 * H));
    expect(lastLook(now)).toBeUndefined();
    markBack(now);
    expect(lastLook(now)?.getTime()).toBe(ago(11 * H).getTime());
  });

  it("keeps the night through a glance away", () => {
    markAway(ago(11 * H));
    markBack(ago(H));
    markAway(ago(MIN_AWAY_MS - 1));
    markBack(now);
    expect(lastLook(now)?.getTime()).toBe(ago(11 * H).getTime());
  });

  it("ignores a time in the future, anything that is not a time, and more than a week back", () => {
    window.localStorage.setItem(LAST_LOOK_KEY, String(now.getTime() + H));
    expect(lastLook(now)).toBeUndefined();
    window.localStorage.setItem(LAST_LOOK_KEY, "soon");
    expect(lastLook(now)).toBeUndefined();
    window.localStorage.setItem(LAST_LOOK_KEY, String(ago(8 * 24 * H).getTime()));
    expect(lastLook(now)).toBeUndefined();
  });
});
