import { afterEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { create } from "@bufbuild/protobuf";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { AttachmentLimitsSchema } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { resetFiles } from "../lib/attachments";
import { today } from "../test/build";
import { Composer } from "./Composer";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

afterEach(() => resetFiles());

// The first bytes of a PNG: enough for Semper to know it is one.
function screenshot(name = "image.png"): File {
  return new File([new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 1, 2, 3, 4])], name, { type: "image/png" });
}

function renderAgent(data: SemperData, sendHoldMs = 0, path = "/agent/claude:demo-blog") {
  const history = createMemoryHistory({ initialEntries: [path] });
  return render(<App data={data} since={since} now={now} history={history} demo sendHoldMs={sendHoldMs} />);
}

async function box(name = "Message blog") {
  return (await screen.findByRole("textbox", { name })) as HTMLTextAreaElement;
}

function paste(el: HTMLElement, files: File[], text = "") {
  fireEvent.paste(el, { clipboardData: { files, types: ["Files"], getData: () => text } });
}

function tray() {
  return screen.getByRole("list", { name: "Files to send" });
}

describe("files in the agent's composer", () => {
  it("pastes a screenshot, shows it, sends it with the text, and the thread shows it", async () => {
    const data = demoData(now, { acceptDelayMs: 5, replyDelayMs: 20 });
    const upload = vi.spyOn(data, "uploadAttachment");
    renderAgent(data);
    const el = await box();
    paste(el, [screenshot()]);
    const img = (await within(tray()).findByRole("img")) as HTMLImageElement;
    expect(img.alt).toMatch(/^Screenshot \d{4}-\d{2}-\d{2} at \d{2}\.\d{2}\.\d{2}\.png$/);
    expect(img.src).toMatch(/^data:image\/png;base64,/);
    await waitFor(() => expect(upload).toHaveBeenCalledTimes(1));
    const send = screen.getByRole("button", { name: "Send" }) as HTMLButtonElement;
    await waitFor(() => expect(send.disabled).toBe(false)); // a file alone is enough

    fireEvent.change(el, { target: { value: "What is wrong here?" } });
    fireEvent.keyDown(el, { key: "Enter" });
    expect(screen.queryByRole("list", { name: "Files to send" })).toBeNull();
    expect(await screen.findByText("I have the file you sent.", { exact: false })).toBeTruthy();
    const msg = screen.getByText("What is wrong here?", { selector: ".bubble" }).closest(".msg-user") as HTMLElement;
    await waitFor(() => expect(msg.hasAttribute("data-phase")).toBe(false));
    expect(within(msg).getByRole("img").getAttribute("alt")).toMatch(/^Screenshot /);
  });

  it("opens the whole picture on a click, also right after it was sent", async () => {
    renderAgent(demoData(now, { acceptDelayMs: 5, replyDelayMs: 20 }));
    const el = await box();
    paste(el, [screenshot("shot.png")]);
    const send = screen.getByRole("button", { name: "Send" }) as HTMLButtonElement;
    await waitFor(() => expect(send.disabled).toBe(false));
    fireEvent.click(send);
    const link = await screen.findByRole("link", { name: "Open shot.png" });
    expect(link.getAttribute("href")).toMatch(/^\/attachments\/[0-9a-f]{64}\?name=shot\.png/);
    expect((within(link).getByRole("img") as HTMLImageElement).src).toMatch(/^data:/); // the picture this page has shows at once
  });

  it("takes dropped files and lets you remove one", async () => {
    renderAgent(demoData(now));
    const el = await box();
    fireEvent.drop(el.closest("form")!, { dataTransfer: { files: [screenshot("a.png"), new File(["notes"], "notes.md", { type: "text/markdown" })], types: ["Files"] } });
    expect(await within(tray()).findByText("notes.md")).toBeTruthy();
    expect(within(tray()).getByRole("img", { name: "a.png" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Remove notes.md" }));
    expect(within(tray()).queryByText("notes.md")).toBeNull();
  });

  it("says why a file cannot go, and keeps send off", async () => {
    renderAgent(demoData(now));
    const el = await box();
    paste(el, [new File(["<html></html>"], "page.html", { type: "text/html" })]);
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toMatch(/^Semper cannot send page\.html\./);
    expect(document.getElementById(el.getAttribute("aria-describedby")!)).toBe(alert);
    expect(screen.queryByRole("list", { name: "Files to send" })).toBeNull();
  });

  it("puts the text and the files back on Undo", async () => {
    const data = demoData(now);
    const sendPrompt = vi.spyOn(data, "sendPrompt");
    renderAgent(data, 5_000);
    const el = await box();
    paste(el, [screenshot("shot.png")]);
    const send = screen.getByRole("button", { name: "Send" }) as HTMLButtonElement;
    fireEvent.change(el, { target: { value: "Look" } });
    await waitFor(() => expect(send.disabled).toBe(false));
    fireEvent.keyDown(el, { key: "Enter" });
    const held = screen.getByText("Look", { selector: ".bubble" }).closest(".msg-user") as HTMLElement;
    expect(within(held).getByRole("img", { name: "shot.png" })).toBeTruthy();
    fireEvent.click(within(held).getByRole("button", { name: "Undo" }));
    expect(el.value).toBe("Look");
    expect(within(tray()).getByRole("img", { name: "shot.png" })).toBeTruthy();
    expect(sendPrompt).not.toHaveBeenCalled();
  });

  it("sends the files by id, with the text, once the hold passed", async () => {
    const data = demoData(now);
    const sendPrompt = vi.spyOn(data, "sendPrompt");
    renderAgent(data);
    const el = await box();
    paste(el, [screenshot("shot.png")]);
    const send = screen.getByRole("button", { name: "Send" }) as HTMLButtonElement;
    await waitFor(() => expect(send.disabled).toBe(false));
    fireEvent.click(send);
    await waitFor(() => expect(sendPrompt).toHaveBeenCalledTimes(1));
    const req = sendPrompt.mock.calls[0]![0] as { text: string; attachments: { id: string; name: string }[] };
    expect(req.text).toBe("");
    expect(req.attachments).toHaveLength(1);
    expect(req.attachments[0]!.id).toMatch(/^[0-9a-f]{64}$/);
    expect(req.attachments[0]!.name).toBe("shot.png");
  });
});

describe("a provider that takes text only", () => {
  it("says so where the files would go", async () => {
    render(<Composer botKey="hermes:hermes-agent" botName="Hermes" onSend={() => {}} />);
    fireEvent.click(screen.getByRole("button", { name: "Attach files" }));
    expect(screen.getByRole("alert").textContent).toBe("Hermes takes text only, so Semper cannot send it files.");
    paste(screen.getByRole("textbox", { name: "Message Hermes" }), [screenshot()]);
    expect(screen.queryByRole("list", { name: "Files to send" })).toBeNull();
  });

  // A bot of your own on a small model on this computer (DECISIONS 382).
  it("says what a bot's model cannot take, and what works, before anything is sent", async () => {
    const data = demoData(now);
    const snapshot = data.getSnapshot;
    data.getSnapshot = async (...args) => {
      const s = await snapshot(...args);
      for (const p of s.providers) {
        p.attachments = create(AttachmentLimitsSchema, { images: true, files: true, name: "small:4b", mimeTypes: ["image/png", "text/plain"], whyNot: "For a PDF, attach screenshots of its pages." });
      }
      return s;
    };
    renderAgent(data);
    paste(await box(), [new File(["%PDF-1.7"], "bill.pdf", { type: "application/pdf" })]);
    expect(await screen.findByText("small:4b cannot take bill.pdf. For a PDF, attach screenshots of its pages.")).toBeTruthy();
    expect((screen.getByRole("button", { name: "Send" }) as HTMLButtonElement).disabled).toBe(true);
  });

  // The model's server was off, and the person starts it with the file still there (DECISIONS 393).
  it("asks again while a file is refused, and takes it once the bot's model can", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const data = demoData(now);
      const snapshot = data.getSnapshot;
      const whyNot = "The model server at 127.0.0.1:11434/v1 is not answering, so Semper does not know if it sees images. Start Ollama or LM Studio.";
      let off = true;
      let asked = 0;
      data.getSnapshot = async (...args) => {
        asked++;
        const s = await snapshot(...args);
        for (const p of s.providers) {
          p.attachments = create(AttachmentLimitsSchema, { files: true, name: "small:4b", mimeTypes: off ? ["text/plain"] : ["text/plain", "image/png"], whyNot: off ? whyNot : "" });
        }
        return s;
      };
      renderAgent(data);
      paste(await box(), [screenshot("shot.png")]);
      expect(await screen.findByText(`small:4b cannot take shot.png. ${whyNot}`)).toBeTruthy();
      off = false;
      await act(() => vi.advanceTimersByTimeAsync(5_000));
      await waitFor(() => expect(screen.queryByText(/is not answering/)).toBeNull());
      await waitFor(() => expect((screen.getByRole("button", { name: "Send" }) as HTMLButtonElement).disabled).toBe(false));
      // Nothing is refused now, so nothing more is asked.
      const then = asked;
      await act(() => vi.advanceTimersByTimeAsync(20_000));
      expect(asked).toBe(then);
    } finally {
      vi.useRealTimers();
    }
  });

  it("names Claude's own limit before anything is sent", async () => {
    renderAgent(demoData(now, { everyAsk: true }), 0, "/agent/claude:demo-builder");
    const el = (await screen.findAllByRole("textbox")).find((t) => t.getAttribute("placeholder")?.startsWith("Message")) as HTMLTextAreaElement;
    const big = new File([new Uint8Array(4 * 1024 * 1024).fill(1).map((x, i) => (i < 4 ? [0x89, 0x50, 0x4e, 0x47][i]! : x))], "big.png", { type: "image/png" });
    paste(el, [big]);
    expect(await screen.findByText("big.png is 4 MB; Claude takes images up to 3.8 MB.")).toBeTruthy();
    expect((screen.getByRole("button", { name: "Send" }) as HTMLButtonElement).disabled).toBe(true);
  });
});
