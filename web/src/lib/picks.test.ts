import { describe, expect, it } from "vitest";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { AskAction, AskSchema, type Ask } from "../gen/semper/v1/semper_pb";
import { emptyPicks, pickForm, picksChoice, picksLabel, togglePick, typePick, type PickForm } from "./picks";

const opts = (...values: string[]) => values.map((v) => ({ label: v.toUpperCase(), value: v }));

function ask(extra: MessageInitShape<typeof AskSchema>): Ask {
  return create(AskSchema, { kind: "choice", prompt: "Weekend menu picks", actions: [AskAction.CHOOSE, AskAction.SKIP], ...extra });
}

const steps: PickForm = pickForm(
  ask({
    steps: [
      { prompt: "Mains", options: opts("chicken", "beef", "tofu"), multiSelect: true },
      { prompt: "Sides", options: opts("rice", "greens"), multiSelect: true, allowCustom: true },
      { prompt: "Breakfast", options: opts("oats", "eggs"), allowCustom: true },
    ],
  }),
)!;

describe("pickForm", () => {
  it("is every step of a choice in steps", () => {
    expect(steps.inSteps).toBe(true);
    expect(steps.steps.map((s) => [s.prompt, s.multiSelect, s.allowCustom, s.options.length])).toEqual([
      ["Mains", true, false, 3],
      ["Sides", true, true, 2],
      ["Breakfast", false, true, 2],
    ]);
  });

  it("is one step without its own question for a multi-select choice", () => {
    const f = pickForm(ask({ multiSelect: true, allowCustom: true, options: opts("a", "b") }))!;
    expect(f.inSteps).toBe(false);
    expect(f.steps).toHaveLength(1);
    expect(f.steps[0]!.prompt).toBe("");
    expect(f.steps[0]!.multiSelect).toBe(true);
    expect(f.steps[0]!.allowCustom).toBe(true);
  });

  it("is nothing for a choice of one pick, or one without options", () => {
    expect(pickForm(ask({ options: opts("a", "b") }))).toBeUndefined();
    expect(pickForm(ask({ multiSelect: true }))).toBeUndefined();
    expect(pickForm(undefined)).toBeUndefined();
  });
});

describe("picking", () => {
  it("toggles several in a multi-select step, one in a step of one", () => {
    let p = emptyPicks(steps);
    p = togglePick(steps, p, 0, "tofu");
    p = togglePick(steps, p, 0, "chicken");
    p = togglePick(steps, p, 0, "tofu");
    expect(p[0]!.values).toEqual(["chicken"]);
    p = togglePick(steps, p, 2, "oats");
    p = togglePick(steps, p, 2, "eggs");
    expect(p[2]!.values).toEqual(["eggs"]);
    p = togglePick(steps, p, 2, "eggs");
    expect(p[2]!.values).toEqual([]);
  });

  it("lets typing replace the pick in a step of one, and the other way round", () => {
    let p = togglePick(steps, emptyPicks(steps), 2, "oats");
    p = typePick(steps, p, 2, "toast");
    expect(p[2]).toEqual({ values: [], text: "toast" });
    p = togglePick(steps, p, 2, "eggs");
    expect(p[2]).toEqual({ values: ["eggs"], text: "" });
    // In a multi-select step, both stay.
    p = togglePick(steps, p, 1, "rice");
    p = typePick(steps, p, 1, "beans");
    expect(p[1]).toEqual({ values: ["rice"], text: "beans" });
  });
});

describe("picksChoice", () => {
  it("is nothing while nothing is picked", () => {
    expect(picksChoice(steps, emptyPicks(steps))).toBeUndefined();
    expect(picksChoice(steps, typePick(steps, emptyPicks(steps), 1, "   "))).toBeUndefined();
  });

  it("sends every step, picks in the options' order, typed answers trimmed", () => {
    let p = emptyPicks(steps);
    p = togglePick(steps, p, 0, "tofu");
    p = togglePick(steps, p, 0, "chicken");
    p = typePick(steps, p, 1, "  beans ");
    const c = picksChoice(steps, p)!;
    expect(c.action).toBe(AskAction.CHOOSE);
    expect(c.values).toEqual([]);
    expect(c.steps).toEqual([
      { values: ["chicken", "tofu"], text: "" },
      { values: [], text: "beans" },
      { values: [], text: "" },
    ]);
    expect(c.label).toBe("CHICKEN, TOFU, beans");
  });

  it("sends a multi-select choice's picks as values, with its typed answer", () => {
    const f = pickForm(ask({ multiSelect: true, allowCustom: true, options: opts("a", "b", "c") }))!;
    let p = togglePick(f, emptyPicks(f), 0, "c");
    p = togglePick(f, p, 0, "a");
    p = typePick(f, p, 0, " d ");
    const c = picksChoice(f, p)!;
    expect(c.values).toEqual(["a", "c"]);
    expect(c.text).toBe("d");
    expect(c.steps).toBeUndefined();
    expect(picksLabel(f, p)).toBe("A, C, d");
  });
});
