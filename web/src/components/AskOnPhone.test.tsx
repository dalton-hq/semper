import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { ActionState, AnswerAskResponseSchema, AskAction, type AnswerAskRequest } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { answerBytes, type PhoneSigner } from "../lib/deviceAnswer";
import { CANNOT_APPROVE, phoneSigner, type SemperPhone } from "../lib/phone";
import { today } from "../test/build";

// Answering on a paired phone (DECISIONS 223): signed at the tap over what
// goes out, then the same Undo window, then one AnswerAsk carrying it.

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

afterEach(() => {
  vi.useRealTimers();
  window.localStorage.clear();
});

function renderOnPhone(data: SemperData, signer: PhoneSigner) {
  const history = createMemoryHistory({ initialEntries: ["/agent/hermes:demo-social"] });
  render(<App data={data} since={since} now={now} history={history} signer={signer} />);
}

function row(scope: HTMLElement, label: string): HTMLButtonElement {
  return within(within(scope).getByRole("group", { name: "Answers" })).getByRole("button", { name: new RegExp(`^${label}`) }) as HTMLButtonElement;
}

const queued = create(AnswerAskResponseSchema, { status: { clientRequestId: "x", interruptId: "demo-int-social-ask", state: ActionState.QUEUED } });

describe("An answer on a paired phone", () => {
  it("is signed at the tap, keeps the Undo window, and goes once with its signature", async () => {
    const answerAsk = vi.fn().mockResolvedValue(queued);
    const sign = vi.fn().mockResolvedValue(new Uint8Array([9, 9]));
    renderOnPhone({ ...demoData(now), answerAsk }, { daemonId: "d1", deviceId: "dev_1", sign });
    const d = await screen.findByRole("region", { name: "social asks" });
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    fireEvent.click(row(d, "Approve"));
    await act(async () => {
      await Promise.resolve();
    });
    expect(sign).toHaveBeenCalledTimes(1);
    expect(sign.mock.calls[0]![1]).toBe("Answer: Approve");
    act(() => vi.advanceTimersByTime(4_999));
    expect(answerAsk).not.toHaveBeenCalled();
    act(() => vi.advanceTimersByTime(1));
    expect(answerAsk).toHaveBeenCalledTimes(1);
    const req = answerAsk.mock.calls[0]![0] as AnswerAskRequest;
    expect(req.deviceSignature?.deviceId).toBe("dev_1");
    expect(Array.from(req.deviceSignature!.signature)).toEqual([9, 9]);
    // What was signed is what went out.
    const signed = sign.mock.calls[0]![0] as Uint8Array;
    expect(Array.from(signed)).toEqual(
      Array.from(
        answerBytes({
          daemonId: "d1",
          deviceId: "dev_1",
          interruptId: req.interruptId,
          entryHash: req.entryHash,
          action: AskAction.CHOOSE,
          values: ["Approve"],
          text: "",
          steps: [],
          clientRequestId: req.clientRequestId,
          signedAtMs: Number(req.deviceSignature!.signedAtMs),
        }),
      ),
    );
    expect(req.entryHash).toBe("demo-social-1-e2-v1");
  });

  it("sends nothing when Undo is pressed, or when Face ID is cancelled", async () => {
    const answerAsk = vi.fn().mockResolvedValue(queued);
    const cancelled = Object.assign(new Error("cancelled"), { name: "SignCancelled" });
    const sign = vi.fn().mockResolvedValueOnce(new Uint8Array([1])).mockRejectedValueOnce(cancelled);
    renderOnPhone({ ...demoData(now), answerAsk }, { daemonId: "d1", deviceId: "dev_1", sign });
    const d = await screen.findByRole("region", { name: "social asks" });
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    fireEvent.click(row(d, "Approve"));
    await act(async () => {
      await Promise.resolve();
    });
    fireEvent.click(within(d).getByRole("button", { name: "Undo" }));
    fireEvent.click(row(d, "Approve"));
    await act(async () => {
      await Promise.resolve();
    });
    act(() => vi.advanceTimersByTime(20_000));
    expect(sign).toHaveBeenCalledTimes(2);
    expect(answerAsk).not.toHaveBeenCalled();
    expect(within(d).queryByRole("alert")).toBeNull();
  });

  it("says why when this phone cannot answer, and sends nothing", async () => {
    const answerAsk = vi.fn().mockResolvedValue(queued);
    const phone = { canApprove: false, signApproval: vi.fn() } as unknown as SemperPhone;
    const signer = phoneSigner(phone, { baseUrl: "", token: "", daemonId: "d1", deviceId: "dev_1", computer: "Studio Mac" });
    renderOnPhone({ ...demoData(now), answerAsk }, signer);
    const d = await screen.findByRole("region", { name: "social asks" });
    fireEvent.click(row(d, "Approve"));
    await waitFor(() => expect(within(d).getByText(`Not answered: ${CANNOT_APPROVE}`)).toBeTruthy());
    expect(answerAsk).not.toHaveBeenCalled();
    expect(phone.signApproval).not.toHaveBeenCalled();
  });
});
