import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { SendPromptResponseSchema, SendState } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "./data";
import { HOLD_CHOICES, holdWords, readHold, setHold } from "./hold";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

afterEach(() => {
  window.localStorage.clear();
  setHold(5_000);
});

function renderAt(path: string, data: SemperData) {
  const history = createMemoryHistory({ initialEntries: [path] });
  // No sendHoldMs: the app reads the Undo window from Settings.
  return render(<App data={data} since={since} now={now} history={history} demo />);
}

function accepted() {
  return vi.fn().mockResolvedValue(create(SendPromptResponseSchema, { nonce: "n", state: SendState.ACCEPTED }));
}

async function sendInThread(text: string) {
  const el = await screen.findByRole("textbox", { name: "Message blog" });
  fireEvent.change(el, { target: { value: text } });
  fireEvent.keyDown(el, { key: "Enter" });
  return screen.getByText(text, { selector: ".bubble" }).closest(".msg-user") as HTMLElement;
}

describe("the Undo window", () => {
  it("is 5 s unless chosen otherwise, and only takes the four choices", () => {
    expect(HOLD_CHOICES.map(holdWords)).toEqual(["Off", "3 s", "5 s", "10 s"]);
    expect(readHold()).toBe(5_000);
    setHold(10_000);
    expect(readHold()).toBe(10_000);
    setHold(7_000);
    expect(readHold()).toBe(10_000);
    setHold(0);
    expect(readHold()).toBe(0);
  });

  it("shows 5 s chosen in Settings by default, and Off says there is no Undo", async () => {
    renderAt("/settings", demoData(now));
    const dialog = await screen.findByRole("dialog", { name: "Settings" });
    fireEvent.click(within(dialog).getByRole("tab", { name: "Sending" }));
    const group = within(dialog).getByRole("group", { name: "Undo window before sending" });
    expect((within(group).getByRole("radio", { name: "5 s" }) as HTMLInputElement).checked).toBe(true);
    fireEvent.click(within(group).getByRole("radio", { name: "Off" }));
    expect(within(group).getByText("Messages send at once. There is no Undo.")).toBeTruthy();
    expect(readHold()).toBe(0);
  });

  it.each([
    [3_000, "Sending in 3 s"],
    [5_000, "Sending in 5 s"],
    [10_000, "Sending in 10 s"],
  ])("waits %i ms when chosen", async (ms, words) => {
    setHold(ms);
    const sendPrompt = accepted();
    renderAt("/agent/claude:demo-blog", { ...demoData(now), sendPrompt });
    const bubble = await sendInThread("Write it up");
    expect(within(bubble).getByText(words)).toBeTruthy();
    expect(within(bubble).getByRole("button", { name: "Undo" })).toBeTruthy();
    expect(sendPrompt).not.toHaveBeenCalled();
  });

  it("changes the countdown from Settings", async () => {
    renderAt("/agent/claude:demo-blog", { ...demoData(now), sendPrompt: accepted() });
    await screen.findByRole("heading", { level: 1, name: "blog" });
    fireEvent.keyDown(window, { key: ",", metaKey: true });
    const dialog = await screen.findByRole("dialog", { name: "Settings" });
    fireEvent.click(within(dialog).getByRole("tab", { name: "Sending" }));
    fireEvent.click(within(dialog).getByRole("radio", { name: "3 s" }));
    fireEvent.click(within(dialog).getByRole("button", { name: "Close" }));
    const bubble = await sendInThread("Write it up");
    expect(within(bubble).getByText("Sending in 3 s")).toBeTruthy();
  });

  it("sends at once with no Undo when Off", async () => {
    setHold(0);
    const sendPrompt = accepted();
    renderAt("/agent/claude:demo-blog", { ...demoData(now), sendPrompt });
    const bubble = await sendInThread("Write it up");
    expect(sendPrompt).toHaveBeenCalledTimes(1);
    expect(within(bubble).queryByRole("button", { name: "Undo" })).toBeNull();
    expect(await within(bubble).findByText("Sent")).toBeTruthy();
  });
});
