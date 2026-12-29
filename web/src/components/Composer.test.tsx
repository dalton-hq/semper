import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { Code, ConnectError } from "@connectrpc/connect";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { SendPromptResponseSchema, SendState } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { today } from "../test/build";
import { Composer, MAX_PROMPT } from "./Composer";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

function box(): HTMLTextAreaElement {
  return screen.getByRole("textbox", { name: /Message/ }) as HTMLTextAreaElement;
}

function sendButton(): HTMLButtonElement {
  return screen.getByRole("button", { name: "Send" }) as HTMLButtonElement;
}

describe("Composer", () => {
  it("keeps send off while there is nothing to send", () => {
    render(<Composer botKey="k1" botName="blog" onSend={() => {}} />);
    expect(box().placeholder).toBe("Message blog");
    expect(sendButton().disabled).toBe(true);
    fireEvent.change(box(), { target: { value: "   " } });
    expect(sendButton().disabled).toBe(true);
    fireEvent.change(box(), { target: { value: "Write it up" } });
    expect(sendButton().disabled).toBe(false);
  });

  it("sends on Enter, trimmed, and clears; Shift+Enter does not send", () => {
    const onSend = vi.fn();
    render(<Composer botKey="k2" botName="blog" onSend={onSend} />);
    fireEvent.change(box(), { target: { value: "  Write it up \n" } });
    fireEvent.keyDown(box(), { key: "Enter", shiftKey: true });
    expect(onSend).not.toHaveBeenCalled();
    fireEvent.keyDown(box(), { key: "Enter" });
    expect(onSend).toHaveBeenCalledWith("Write it up");
    expect(box().value).toBe("");
  });

  it("continues a list on Shift+Enter and ends it on an empty item (DECISIONS 191)", () => {
    const onSend = vi.fn();
    render(<Composer botKey="k-list" botName="blog" onSend={onSend} />);
    const el = box();
    fireEvent.change(el, { target: { value: "- this week or the next" } });
    el.setSelectionRange(el.value.length, el.value.length);
    fireEvent.keyDown(el, { key: "Enter", shiftKey: true });
    expect(el.value).toBe("- this week or the next\n- ");
    expect(el.selectionStart).toBe(el.value.length);
    // An empty item: the marker goes, and the list ends.
    fireEvent.keyDown(el, { key: "Enter", shiftKey: true });
    expect(el.value).toBe("- this week or the next\n");
    expect(el.selectionStart).toBe(el.value.length);
    expect(onSend).not.toHaveBeenCalled();
  });

  it("shows a list as you write it: a dash and a space become a bullet (DECISIONS 191)", () => {
    render(<Composer botKey="k-bullet" botName="blog" onSend={() => {}} />);
    const el = box();
    fireEvent.change(el, { target: { value: "-" } });
    el.setSelectionRange(1, 1);
    fireEvent.keyDown(el, { key: " " });
    expect(el.value).toBe("• ");
    expect(el.selectionStart).toBe(2);
    fireEvent.change(el, { target: { value: "• one" } });
    el.setSelectionRange(el.value.length, el.value.length);
    fireEvent.keyDown(el, { key: "Enter", shiftKey: true });
    expect(el.value).toBe("• one\n• ");
  });

  it("counts up a numbered list on Shift+Enter", () => {
    render(<Composer botKey="k-numbered" botName="blog" onSend={() => {}} />);
    const el = box();
    fireEvent.change(el, { target: { value: "1. Draft it" } });
    el.setSelectionRange(el.value.length, el.value.length);
    fireEvent.keyDown(el, { key: "Enter", shiftKey: true });
    expect(el.value).toBe("1. Draft it\n2. ");
  });

  it("sends with the button too", () => {
    const onSend = vi.fn();
    render(<Composer botKey="k3" botName="blog" onSend={onSend} />);
    fireEvent.change(box(), { target: { value: "Go" } });
    fireEvent.click(sendButton());
    expect(onSend).toHaveBeenCalledWith("Go");
  });

  it("sends a long paste: the provider decides what is too long, not Semper (DECISIONS 168)", () => {
    const onSend = vi.fn();
    render(<Composer botKey="k4" botName="blog" onSend={onSend} />);
    const page = "A whole web page. ".repeat(3_000);
    fireEvent.change(box(), { target: { value: page } });
    expect(screen.queryByRole("alert")).toBeNull();
    fireEvent.click(sendButton());
    expect(onSend.mock.calls[0]?.[0]).toBe(page.trim());
  });

  it("refuses only a runaway paste past the daemon's safety cap, and says so", () => {
    expect(MAX_PROMPT).toBe(1_000_000);
    render(<Composer botKey="k4b" botName="blog" onSend={() => {}} />);
    fireEvent.change(box(), { target: { value: "x".repeat(MAX_PROMPT + 1) } });
    expect(sendButton().disabled).toBe(true);
    expect(screen.getByRole("alert").textContent).toMatch(/longer than 1,000,000 characters/);
  });

  it("keeps a draft per agent", () => {
    const { unmount } = render(<Composer botKey="k5" botName="blog" onSend={() => {}} />);
    fireEvent.change(box(), { target: { value: "half a thought" } });
    unmount();
    render(<Composer botKey="k5" botName="blog" onSend={() => {}} />);
    expect(box().value).toBe("half a thought");
  });
});

// The Sending tests below send at once; the hold has its own tests at the end.
function renderAgent(data: SemperData, sendHoldMs = 0) {
  const history = createMemoryHistory({ initialEntries: ["/agent/claude:demo-blog"] });
  return { history, ...render(<App data={data} since={since} now={now} history={history} demo sendHoldMs={sendHoldMs} />) };
}

async function type(text: string) {
  const el = (await screen.findByRole("textbox", { name: "Message blog" })) as HTMLTextAreaElement;
  fireEvent.change(el, { target: { value: text } });
  fireEvent.keyDown(el, { key: "Enter" });
}

function bubble(text: string): HTMLElement {
  return screen.getByText(text, { selector: ".bubble" }).closest(".msg-user") as HTMLElement;
}

describe("Sending", () => {
  it("shows the message at once as sending, then sent", async () => {
    let answer: (v: ReturnType<typeof create<typeof SendPromptResponseSchema>>) => void = () => {};
    const demo = demoData(now);
    const sendPrompt = vi.fn(
      () =>
        new Promise<ReturnType<typeof create<typeof SendPromptResponseSchema>>>((resolve) => {
          answer = resolve;
        }),
    );
    renderAgent({ ...demo, sendPrompt });
    await type("Write it up");
    expect(within(bubble("Write it up")).getByText("Sending")).toBeTruthy();
    const req = (sendPrompt.mock.calls[0] as unknown as [{ botKey: string; text: string; clientRequestId: string }])[0];
    expect(req.botKey).toBe("claude:demo-blog");
    expect(req.text).toBe("Write it up");
    expect(req.clientRequestId).toMatch(/^[0-9a-f-]{36}$/);
    answer(create(SendPromptResponseSchema, { nonce: "n1", state: SendState.ACCEPTED }));
    expect(await within(bubble("Write it up")).findByText("Sent")).toBeTruthy();
  });

  it("says why a refused message was not sent, and retries it with a new request id", async () => {
    const demo = demoData(now);
    const sendPrompt = vi
      .fn()
      .mockResolvedValueOnce(create(SendPromptResponseSchema, { state: SendState.REJECTED, error: "Sends are off for this agent in development" }))
      .mockResolvedValueOnce(create(SendPromptResponseSchema, { nonce: "n2", state: SendState.ACCEPTED }));
    renderAgent({ ...demo, sendPrompt });
    await type("Write it up");
    expect(await within(bubble("Write it up")).findByText("Not sent: Sends are off for this agent in development.")).toBeTruthy();
    fireEvent.click(within(bubble("Write it up")).getByRole("button", { name: "Retry" }));
    expect(await within(bubble("Write it up")).findByText("Sent")).toBeTruthy();
    const ids = sendPrompt.mock.calls.map((c) => (c[0] as { clientRequestId: string }).clientRequestId);
    expect(ids[0]).not.toBe(ids[1]);
  });

  it("says a send the daemon refused was not sent, instead of calling it lost", async () => {
    const demo = demoData(now);
    const sendPrompt = vi
      .fn()
      .mockRejectedValueOnce(new ConnectError("this dev build sends only to the agents you allow", Code.PermissionDenied));
    renderAgent({ ...demo, sendPrompt });
    await type("Write it up");
    expect(await within(bubble("Write it up")).findByText("Not sent: this dev build sends only to the agents you allow.")).toBeTruthy();
    expect(within(bubble("Write it up")).queryByText(/did not answer/)).toBeNull();
  });

  it("retries a send whose answer was lost with the same request id, so it never goes twice", async () => {
    const demo = demoData(now);
    const sendPrompt = vi
      .fn()
      .mockRejectedValueOnce(new ConnectError("connection reset", Code.Unavailable))
      .mockResolvedValueOnce(create(SendPromptResponseSchema, { nonce: "n3", state: SendState.QUEUED }));
    renderAgent({ ...demo, sendPrompt });
    await type("Write it up");
    expect(await within(bubble("Write it up")).findByText(/Semper did not answer \(connection reset\)\. Retry is safe/)).toBeTruthy();
    fireEvent.click(within(bubble("Write it up")).getByRole("button", { name: "Retry" }));
    // Queued: still sending until the daemon says it was delivered.
    expect(await within(bubble("Write it up")).findByText("Sending")).toBeTruthy();
    const ids = sendPrompt.mock.calls.map((c) => (c[0] as { clientRequestId: string }).clientRequestId);
    expect(ids[0]).toBe(ids[1]);
  });

  it("asks you to check the thread once delivery checks run out, without offering a blind retry", async () => {
    const sendPrompt = vi.fn().mockResolvedValue(create(SendPromptResponseSchema, { state: SendState.UNKNOWN }));
    renderAgent({ ...demoData(now), sendPrompt });
    await type("Write it up");
    const row = within(bubble("Write it up"));
    expect(await row.findByText(/Look at the thread before sending it again/)).toBeTruthy();
    expect(row.queryByRole("button", { name: "Retry" })).toBeNull();
    fireEvent.click(row.getByRole("button", { name: "Discard" }));
    expect(screen.queryByText("Write it up", { selector: ".bubble" })).toBeNull();
    expect(sendPrompt).toHaveBeenCalledTimes(1);
  });

  it("lets you discard a message that was not sent", async () => {
    const demo = demoData(now);
    const sendPrompt = vi.fn().mockResolvedValue(create(SendPromptResponseSchema, { state: SendState.REJECTED, error: "No" }));
    renderAgent({ ...demo, sendPrompt });
    await type("Write it up");
    fireEvent.click(await within(bubble("Write it up")).findByRole("button", { name: "Discard" }));
    expect(screen.queryByText("Write it up", { selector: ".bubble" })).toBeNull();
  });

  it("on the demo, the agent answers a moment later and the thread shows both", async () => {
    renderAgent(demoData(now, { acceptDelayMs: 5, replyDelayMs: 20 }));
    await type("Write up the new release notes too");
    expect(await screen.findByText("On it. I will open a pull request when the draft is ready.")).toBeTruthy();
    // The sent message is now the thread's own, shown once, with no send state left.
    await waitFor(() => expect(screen.getAllByText("Write up the new release notes too", { selector: ".bubble" })).toHaveLength(1));
    expect(bubble("Write up the new release notes too").hasAttribute("data-phase")).toBe(false);
    expect(await screen.findByText("Started a new draft", { selector: ".run-summary" })).toBeTruthy();
  });
});

describe("Holding a message for 5 s", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  function accepted() {
    return vi.fn().mockResolvedValue(create(SendPromptResponseSchema, { nonce: "n", state: SendState.ACCEPTED }));
  }

  // The app loads on real timers; the hold runs on fake ones from Enter on.
  async function typeHeld(text: string) {
    const el = (await screen.findByRole("textbox", { name: "Message blog" })) as HTMLTextAreaElement;
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    fireEvent.change(el, { target: { value: text } });
    fireEvent.keyDown(el, { key: "Enter" });
    return el;
  }

  it("shows the message at once as sending in 5 s, and sends exactly once after 5 s", async () => {
    const sendPrompt = accepted();
    renderAgent({ ...demoData(now), sendPrompt }, 5_000);
    await typeHeld("Write it up");
    expect(within(bubble("Write it up")).getByText("Sending in 5 s")).toBeTruthy();
    expect(within(bubble("Write it up")).getByRole("button", { name: "Undo" })).toBeTruthy();
    act(() => vi.advanceTimersByTime(4_999));
    expect(sendPrompt).not.toHaveBeenCalled();
    act(() => vi.advanceTimersByTime(1));
    expect(sendPrompt).toHaveBeenCalledTimes(1);
    act(() => vi.advanceTimersByTime(10_000));
    expect(sendPrompt).toHaveBeenCalledTimes(1);
    expect((sendPrompt.mock.calls[0] as unknown as [{ text: string }])[0].text).toBe("Write it up");
  });

  it("Undo takes it back, puts the text in the composer and sends nothing", async () => {
    const sendPrompt = accepted();
    renderAgent({ ...demoData(now), sendPrompt }, 5_000);
    const el = await typeHeld("Write it up");
    expect(el.value).toBe("");
    fireEvent.click(within(bubble("Write it up")).getByRole("button", { name: "Undo" }));
    expect(screen.queryByText("Write it up", { selector: ".bubble" })).toBeNull();
    expect(el.value).toBe("Write it up");
    act(() => vi.advanceTimersByTime(10_000));
    expect(sendPrompt).not.toHaveBeenCalled();
  });

  it("Escape in the composer takes back the newest message while it waits", async () => {
    const sendPrompt = accepted();
    renderAgent({ ...demoData(now), sendPrompt }, 5_000);
    const el = await typeHeld("Write it up");
    fireEvent.keyDown(el, { key: "Escape" });
    expect(el.value).toBe("Write it up");
    expect(screen.queryByText("Write it up", { selector: ".bubble" })).toBeNull();
    act(() => vi.advanceTimersByTime(10_000));
    expect(sendPrompt).not.toHaveBeenCalled();
  });

  it("keeps counting when you leave the thread", async () => {
    const sendPrompt = accepted();
    const { history } = renderAgent({ ...demoData(now), sendPrompt }, 5_000);
    await typeHeld("Write it up");
    act(() => history.push("/"));
    act(() => vi.advanceTimersByTime(5_000));
    expect(sendPrompt).toHaveBeenCalledTimes(1);
  });

  it("Send now skips the wait", async () => {
    const sendPrompt = accepted();
    renderAgent({ ...demoData(now), sendPrompt }, 5_000);
    await typeHeld("Write it up");
    fireEvent.click(within(bubble("Write it up")).getByRole("button", { name: "Send now" }));
    expect(sendPrompt).toHaveBeenCalledTimes(1);
    act(() => vi.advanceTimersByTime(10_000));
    expect(sendPrompt).toHaveBeenCalledTimes(1);
  });
});
