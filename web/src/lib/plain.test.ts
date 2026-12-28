import { describe, expect, it } from "vitest";
import { plainLine } from "./plain";

// The same cases as the daemon's (internal/fact/plain_test.go): the two must agree.
describe("plainLine", () => {
  it.each([
    ["**Got it.** You wrote:", "Got it. You wrote:"],
    ["## Done, see [the plan](https://a.b)", "Done, see the plan"],
    ["- ran `make test`", "ran make test"],
    ["3 * 4 = 12 and snake_case_name", "3 * 4 = 12 and snake_case_name"],
    ["__Heads up__: *disk* is at 96%", "Heads up: disk is at 96%"],
    ["plain words", "plain words"],
  ])("%s", (line, want) => expect(plainLine(line)).toBe(want));
});
