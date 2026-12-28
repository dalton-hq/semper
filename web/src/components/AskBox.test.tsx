import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { SendPromptResponseSchema, SendState } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

afterEach(() => window.localStorage.clear());

function renderAt(path: string, data: SemperData, sendHoldMs?: number) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return { history, ...render(<App data={data} since={since} now={now} history={history} demo sendHoldMs={sendHoldMs} />) };
}

async function box(): Promise<HTMLTextAreaElement> {
  return (await screen.findByRole("textbox", { name: /^Message/ })) as HTMLTextAreaElement;
}

function modeLine(el: HTMLElement): string {
  return document.getElementById(el.getAttribute("aria-describedby")!)?.textContent ?? "";
}

function type(el: HTMLTextAreaElement, value: string) {
  fireEvent.change(el, { target: { value, selectionStart: value.length, selectionEnd: value.length } });
}

describe("The box above the Inbox (Ask Semper)", () => {
  it("starts on Everyone, and Enter answers from what Semper has seen without waking an agent", async () => {
    const sendPrompt = vi.fn();
    const askSemper = vi.fn(demoData(now).askSemper);
    const { history } = renderAt("/", { ...demoData(now), sendPrompt, askSemper });
    const el = await box();
    expect(within(screen.getByRole("group", { name: "To" })).getByRole("button", { name: /^To everyone/ })).toBeTruthy();
    expect(modeLine(el)).toBe("Semper answers from what it has seen. No agent is woken.");
    type(el, "who is stuck?");
    fireEvent.keyDown(el, { key: "Enter" });
    const answer = await screen.findByRole("region", { name: "Stuck now" });
    const rows = within(answer).getAllByRole("listitem");
    expect(rows.map((r) => r.querySelector(".ask-row-agent")?.textContent)).toEqual(["standup", "social", "muninn"]);
    expect(within(answer).getByText(/^From 7 agents\./)).toBeTruthy();
    expect(within(answer).getByRole("button", { name: "Ask agents instead" })).toBeTruthy();
    expect(askSemper.mock.calls[0]![0]).toMatchObject({ text: "who is stuck?" });
    expect(sendPrompt).not.toHaveBeenCalled();
    expect(history.location.pathname).toBe("/");
  });

  it("says when it cannot answer, and shows what it has", async () => {
    renderAt("/", demoData(now));
    const el = await box();
    type(el, "tell me a joke");
    fireEvent.keyDown(el, { key: "Enter" });
    expect(await screen.findByText("Semper answers questions about what agents did and what needs you. It cannot answer this from what it has seen.")).toBeTruthy();
  });

  it("leads each row to its run", async () => {
    const { history } = renderAt("/", demoData(now));
    const el = await box();
    type(el, "what did blog do today");
    fireEvent.keyDown(el, { key: "Enter" });
    const answer = await screen.findByRole("region", { name: "blog, today" });
    fireEvent.click(within(answer).getByRole("link", { name: /Drafted a post on OOMKilled triage/ }));
    await waitFor(() => expect(history.location.pathname).toMatch(/^\/run\//));
  });

  it("follows the chips and the slash words in its mode line, and /ask never sends", async () => {
    const sendPrompt = vi.fn();
    renderAt("/", { ...demoData(now), sendPrompt });
    const el = await box();
    type(el, "@blg");
    fireEvent.keyDown(el, { key: "Enter" });
    expect(modeLine(el)).toBe("Sends to blog in Claude in 5 s. 1 run.");
    type(el, "/ask what needs me");
    expect(modeLine(el)).toBe("Semper answers from what it has seen. No agent is woken.");
    fireEvent.keyDown(el, { key: "Enter" });
    expect(await screen.findByRole("region", { name: "Needs you now" })).toBeTruthy();
    expect(sendPrompt).not.toHaveBeenCalled();
  });

  it("needs an agent for /send, and sends the text without the word", async () => {
    const sendPrompt = vi.fn().mockResolvedValue(create(SendPromptResponseSchema, { nonce: "n", state: SendState.ACCEPTED }));
    const { history } = renderAt("/", { ...demoData(now), sendPrompt }, 0);
    const el = await box();
    type(el, "/send Check in");
    expect(modeLine(el)).toBe("Pick an agent to send to. Without one, Enter asks Semper.");
    expect((screen.getByRole("button", { name: "Send" }) as HTMLButtonElement).disabled).toBe(true);
    type(el, "/send Check in @trg");
    fireEvent.keyDown(el, { key: "Enter" });
    expect(modeLine(el)).toBe("Sends to triage in Claude now. 1 run.");
    fireEvent.keyDown(el, { key: "Enter" });
    await waitFor(() => expect(sendPrompt).toHaveBeenCalledTimes(1));
    expect(sendPrompt.mock.calls[0]![0]).toMatchObject({ botKey: "claude:demo-triage", text: "Check in" });
    await waitFor(() => expect(history.location.pathname).toBe("/agent/claude%3Ademo-triage"));
  });

  it("turns the question into a message to agents on Ask agents instead", async () => {
    renderAt("/", demoData(now));
    const el = await box();
    type(el, "/ask is the migration done?");
    fireEvent.keyDown(el, { key: "Enter" });
    fireEvent.click(await screen.findByRole("button", { name: "Ask agents instead" }));
    expect(el.value).toBe("is the migration done?");
    expect(screen.getByRole("listbox", { name: "Agents" })).toBeTruthy();
  });
});
