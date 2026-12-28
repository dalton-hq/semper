import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { ActionStatusSchema, AskAction, AskSchema, DetailSchema, InterruptKind, InterruptState } from "../gen/semper/v1/semper_pb";
import { interrupt, today } from "../test/build";
import { askChoices, parseMention } from "./jump";

describe("parseMention", () => {
  it("reads who and what from @agent message", () => {
    expect(parseMention("@blog Draft the next post")).toEqual({ name: "blog", text: "Draft the next post" });
    expect(parseMention("  @blog")).toEqual({ name: "blog", text: "" });
    expect(parseMention("@")).toEqual({ name: "", text: "" });
    expect(parseMention("blog")).toBeUndefined();
  });
});

describe("askChoices", () => {
  const it0 = interrupt("social", { kind: InterruptKind.APPROVAL, created: today(9, 0) });
  const withAsk = (actions: AskAction[], extra = {}) => ({
    ...it0,
    ...extra,
    ask: create(AskSchema, { kind: "choice", options: [{ label: "Yes", value: "y" }], actions }),
  });

  it("offers what the ask allows, and nothing else", () => {
    expect(askChoices(withAsk([AskAction.CHOOSE, AskAction.SKIP, AskAction.REPLY]), "social").map((c) => c.label)).toEqual([
      "Answer social: Yes",
      "Skip social's question",
    ]);
    expect(askChoices(withAsk([AskAction.APPROVE, AskAction.DENY]), "x").map((c) => c.label)).toEqual(["Answer x: Approve once", "Answer x: Deny"]);
    expect(askChoices(withAsk([AskAction.HAND_OFF]), "x")).toEqual([]);
    expect(askChoices(withAsk([AskAction.SKIP]), "x")).toEqual([]);
  });

  it("leaves Approve to the card when there is more to read than the question (DECISIONS 347)", () => {
    const run = (prompt: string) => {
      const it1 = withAsk([AskAction.APPROVE, AskAction.DENY]);
      return askChoices({ ...it1, ask: create(AskSchema, { ...it1.ask, kind: "permission", prompt, details: [create(DetailSchema, { key: "command", value: "rm -rf build" })] }) }, "x").map((c) => c.label);
    };
    expect(run("Clean up")).toEqual(["Answer x: Deny"]);
    expect(run("Run: rm -rf build")).toEqual(["Answer x: Approve once", "Answer x: Deny"]);
  });

  it("says Allow this time on a connect request, as its card does, and never sends a draft from here", () => {
    const connect = { ...it0, ask: create(AskSchema, { kind: "connect", actions: [AskAction.APPROVE, AskAction.SKIP, AskAction.HAND_OFF] }) };
    expect(askChoices(connect, "research").map((c) => [c.label, c.choice.label])).toEqual([
      ["Answer research: Allow this time", "Allow this time"],
      ["Skip research's question", ""],
    ]);
    const draft = { ...it0, ask: create(AskSchema, { kind: "email_draft", actions: [AskAction.SEND_DRAFT, AskAction.DISCARD, AskAction.HAND_OFF] }) };
    expect(askChoices(draft, "inbox")).toEqual([]);
  });

  it("never answers a choice with several picks or steps in one go: those take their card", () => {
    const multi = { ...it0, ask: create(AskSchema, { kind: "choice", multiSelect: true, options: [{ label: "Yes", value: "y" }], actions: [AskAction.CHOOSE, AskAction.SKIP] }) };
    expect(askChoices(multi, "social")).toEqual([]);
    const steps = { ...it0, ask: create(AskSchema, { kind: "choice", steps: [{ prompt: "A", options: [{ label: "Yes", value: "y" }] }], actions: [AskAction.CHOOSE, AskAction.SKIP] }) };
    expect(askChoices(steps, "social")).toEqual([]);
  });

  it("offers none while snoozed or while an answer is on its way", () => {
    expect(askChoices(withAsk([AskAction.CHOOSE], { state: InterruptState.SNOOZED }), "x")).toEqual([]);
    expect(askChoices(withAsk([AskAction.CHOOSE], { pending: create(ActionStatusSchema, {}) }), "x")).toEqual([]);
  });
});
