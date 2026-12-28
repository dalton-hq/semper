import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { ActionState, AnswerAskResponseSchema, SendPromptResponseSchema, SendState } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "./data";
import { leavingFetch } from "./leaving";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

afterEach(() => {
  leave("pageshow");
  hidden(false);
  vi.unstubAllGlobals();
  window.localStorage.clear();
});

function renderAt(path: string, over: Partial<SemperData>) {
  const history = createMemoryHistory({ initialEntries: [path] });
  render(<App data={{ ...demoData(now), ...over }} since={since} now={now} history={history} demo />);
}

const sends = () => vi.fn().mockResolvedValue(create(SendPromptResponseSchema, { nonce: "n", state: SendState.ACCEPTED }));
const answers = () => vi.fn().mockResolvedValue(create(AnswerAskResponseSchema, { status: { clientRequestId: "x", state: ActionState.QUEUED } }));

function leave(type: "pagehide" | "pageshow" = "pagehide") {
  act(() => void window.dispatchEvent(new Event(type)));
}

function hidden(yes: boolean) {
  Object.defineProperty(document, "visibilityState", { configurable: true, get: () => (yes ? "hidden" : "visible") });
  act(() => void document.dispatchEvent(new Event("visibilitychange")));
}

/** A phone's browser, whose timers stop in the background. */
function onAPhone() {
  vi.stubGlobal("matchMedia", (q: string) => ({ matches: q.includes("coarse"), addEventListener: () => {}, removeEventListener: () => {} }));
}

async function write(text: string) {
  const el = await screen.findByRole("textbox", { name: "Message blog" });
  fireEvent.change(el, { target: { value: text } });
  fireEvent.keyDown(el, { key: "Enter" });
  return screen.getByText(text, { selector: ".bubble" }).closest(".msg-user") as HTMLElement;
}

async function approve() {
  const dock = await screen.findByRole("region", { name: "social asks" });
  fireEvent.click(within(within(dock).getByRole("group", { name: "Answers" })).getByRole("button", { name: /^Approve/ }));
}

describe("Leaving within the Undo window", () => {
  it("sends the message you sent, once", async () => {
    const sendPrompt = sends();
    renderAt("/agent/claude:demo-blog", { sendPrompt });
    await write("Write it up");
    expect(sendPrompt).not.toHaveBeenCalled();
    leave();
    expect(sendPrompt).toHaveBeenCalledTimes(1);
    expect(sendPrompt.mock.calls[0]![0]).toMatchObject({ text: "Write it up" });
    leave();
    expect(sendPrompt).toHaveBeenCalledTimes(1);
  });

  it("sends nothing you took back", async () => {
    const sendPrompt = sends();
    renderAt("/agent/claude:demo-blog", { sendPrompt });
    fireEvent.click(within(await write("Write it up")).getByRole("button", { name: "Undo" }));
    leave();
    expect(sendPrompt).not.toHaveBeenCalled();
  });

  it("sends the answer you gave, and none you did not", async () => {
    const answerAsk = answers();
    renderAt("/agent/hermes:demo-social", { answerAsk });
    await screen.findByRole("region", { name: "social asks" });
    leave();
    expect(answerAsk).not.toHaveBeenCalled();
    leave("pageshow");
    await approve();
    leave();
    expect(answerAsk).toHaveBeenCalledTimes(1);
    expect(answerAsk.mock.calls[0]![0]).toMatchObject({ interruptId: "demo-int-social-ask" });
  });

  it("counts a phone that goes to the background, where its timers stop", async () => {
    onAPhone();
    const answerAsk = answers();
    renderAt("/agent/hermes:demo-social", { answerAsk });
    await approve();
    hidden(true);
    expect(answerAsk).toHaveBeenCalledTimes(1);
  });

  it("keeps Undo in another tab or window of a computer", async () => {
    const answerAsk = answers();
    renderAt("/agent/hermes:demo-social", { answerAsk });
    await approve();
    hidden(true);
    expect(answerAsk).not.toHaveBeenCalled();
  });
});

describe("leavingFetch", () => {
  const call = (type: string, body: BodyInit = "{}") => {
    const fetch = vi.fn().mockResolvedValue(new Response());
    vi.stubGlobal("fetch", fetch);
    void leavingFetch("http://x/y", { method: "POST", headers: new Headers({ "Content-Type": type }), body });
    return (fetch.mock.calls[0]![1] as RequestInit).keepalive;
  };

  it("lets a call outlive the page only while the page goes", () => {
    render(<App data={demoData(now)} since={since} now={now} history={createMemoryHistory({ initialEntries: ["/"] })} demo />);
    expect(call("application/json")).toBeUndefined();
    leave();
    expect(call("application/json")).toBe(true);
    // Not a stream, and nothing over what a browser takes.
    expect(call("application/connect+json")).toBeUndefined();
    expect(call("application/json", "x".repeat(61_000))).toBeUndefined();
    leave("pageshow");
    expect(call("application/json")).toBeUndefined();
  });
});
