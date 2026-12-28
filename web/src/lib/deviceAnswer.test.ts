import { readFileSync } from "node:fs";
import { create } from "@bufbuild/protobuf";
import { describe, expect, it, vi } from "vitest";
import { AnswerAskRequestSchema, AskAction } from "../gen/semper/v1/semper_pb";
import { actionName, answerBytes, signAnswer, type SignedAnswer } from "./deviceAnswer";

// The fixture of internal/devices.TestAnswerBytesGolden: both sides build
// the same bytes from it, read from the same file.
const fixture: SignedAnswer = {
  daemonId: "d1",
  deviceId: "dev_x",
  interruptId: "int_1",
  entryHash: "h1",
  action: AskAction.CHOOSE,
  values: ["a", "b\nc"],
  text: "héllo",
  steps: [{ values: ["s1"], text: "t" }],
  clientRequestId: "req-1",
  signedAtMs: 1765600000000,
};

describe("answerBytes", () => {
  it("builds the bytes the daemon checks, byte for byte", () => {
    const golden = new TextEncoder().encode(readFileSync("../testdata/golden/devices/answer_bytes.txt", "utf8"));
    expect(Array.from(answerBytes(fixture))).toEqual(Array.from(golden));
  });

  it("counts a value's length in bytes, so no value can pass for another field", () => {
    const one = answerBytes({ ...fixture, values: ["a\nvalues[] 1\nb"] });
    const two = answerBytes({ ...fixture, values: ["a", "b"] });
    expect(new TextDecoder().decode(one)).not.toEqual(new TextDecoder().decode(two));
  });

  it("names actions as the daemon does", () => {
    expect(actionName(AskAction.APPROVE)).toBe("ASK_ACTION_APPROVE");
    expect(actionName(AskAction.SKIP)).toBe("ASK_ACTION_SKIP");
  });
});

describe("signAnswer", () => {
  it("signs what is sent, for this computer and this phone, at the moment of the tap", async () => {
    const sign = vi.fn().mockResolvedValue(new Uint8Array([1, 2, 3]));
    const req = create(AnswerAskRequestSchema, {
      interruptId: "int_1",
      entryHash: "h1",
      action: AskAction.CHOOSE,
      values: ["a", "b\nc"],
      text: "héllo",
      steps: [{ values: ["s1"], text: "t" }],
      clientRequestId: "req-1",
    });
    const sig = await signAnswer(req, { daemonId: "d1", deviceId: "dev_x", sign }, "Approve: post the launch thread", new Date(1765600000000));
    expect(sig.deviceId).toBe("dev_x");
    expect(sig.signedAtMs).toBe(1765600000000n);
    expect(Array.from(sig.signature)).toEqual([1, 2, 3]);
    expect(sign).toHaveBeenCalledTimes(1);
    const [message, prompt] = sign.mock.calls[0]!;
    expect(Array.from(message as Uint8Array)).toEqual(Array.from(answerBytes(fixture)));
    expect(prompt).toBe("Approve: post the launch thread");
  });

  it("sends nothing when the person cancels Face ID", async () => {
    const sign = vi.fn().mockRejectedValue(new Error("cancelled"));
    const req = create(AnswerAskRequestSchema, { interruptId: "int_1", entryHash: "h1", action: AskAction.APPROVE, clientRequestId: "r" });
    await expect(signAnswer(req, { daemonId: "d1", deviceId: "dev_x", sign }, "Approve", new Date())).rejects.toThrow("cancelled");
  });
});
