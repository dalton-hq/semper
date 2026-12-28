import { describe, expect, it } from "vitest";
import { today } from "../test/build";
import { aliveWords } from "./alive";

const now = today(10, 30);
const since = today(9, 52);

describe("what the page says when Semper does not answer (DECISIONS 325)", () => {
  it("says nothing while it does", () => {
    expect(aliveWords({ alive: "up", since }, "app", now)).toBeUndefined();
  });

  it("says from when the page is, and what to do where you are", () => {
    expect(aliveWords({ alive: "down", since }, "app", now)).toEqual({
      title: "Semper stopped.",
      line: "What you see is from 09:52. The app is starting it again.",
    });
    expect(aliveWords({ alive: "down", since }, "browser", now)?.line).toBe(
      "What you see is from 09:52. If it does not come back, open the Semper app or run semper serve.",
    );
    expect(aliveWords({ alive: "down", since }, "phone", now)?.line).toContain("Check that your computer is awake");
  });

  it("does not call an ended sign-in a stop", () => {
    expect(aliveWords({ alive: "signed_out", since }, "browser", now)).toEqual({
      title: "Your sign-in to Semper ended.",
      line: "Run semper open in a terminal, or open the Semper app.",
    });
    expect(aliveWords({ alive: "signed_out", since }, "app", now)?.line).toBe("The app is signing in again. If this stays, quit Semper and open it again.");
  });
});
