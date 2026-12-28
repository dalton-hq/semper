import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import {
  GetSemperBotMemoryResponseSchema,
  ListSemperBotsResponseSchema,
  SetSemperBotMemoryResponseSchema,
  type SemperBotMemory,
} from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

afterEach(() => {
  vi.restoreAllMocks();
  window.localStorage.clear();
});

const button = (name: string | RegExp) => screen.getByRole("button", { name }) as HTMLButtonElement;
const section = () => screen.findByRole("region", { name: "What it remembers" });

/** The page of a bot made here, with its Details open. */
async function openBot(more: Partial<SemperData> = {}) {
  const data = { ...demoData(now), ...more } as SemperData;
  await data.saveSemperBot({ bot: { name: "scribe", job: "Write the weekly summary." }, baseVersion: "" });
  const history = createMemoryHistory({ initialEntries: ["/agent/semper:demo-own-1"] });
  render(<App data={data} since={since} now={now} history={history} demo />);
  await screen.findByRole("heading", { level: 1, name: "scribe" });
  fireEvent.click(button("Details"));
  return data;
}

const wrote = {
  text: "Reports in one line.\nMara owns exports.",
  version: "3",
  maxChars: 2000,
  changes: [
    { at: timestampFromDate(new Date(now.getTime() - 3_600_000)), added: ["Mara owns exports."], removed: ["Dana owns exports."], before: "Reports in one line.\nDana owns exports.", hadRead: ["Tracker", "the web"] },
    { at: timestampFromDate(new Date(now.getTime() - 7_200_000)), byPerson: true, added: ["Reports in one line."], before: "" },
  ],
};

describe("What a bot remembers (DECISIONS 380)", () => {
  it("is empty at first, and you can write in it", async () => {
    const data = await openBot();
    const set = vi.spyOn(data, "setSemperBotMemory");
    const at = await section();
    expect(within(at).getByText(/^Nothing yet. It writes down/)).toBeTruthy();
    fireEvent.click(within(at).getByRole("button", { name: "Write something" }));
    fireEvent.change(screen.getByLabelText("What it remembers, one thing a line"), { target: { value: "Reports in one line.\n\nMara owns exports." } });
    expect(screen.getByText("39 of 2,000 characters")).toBeTruthy();
    fireEvent.click(button("Save"));
    const notes = await screen.findByRole("list", { name: "Its notes" });
    expect(within(notes).getAllByRole("listitem").map((l) => l.textContent)).toEqual(["Reports in one line.", "Mara owns exports."]);
    expect(set.mock.calls[0]![0]).toMatchObject({ botId: "demo-own-1", baseVersion: "0" });
    expect(screen.getByText("1 change")).toBeTruthy();
  });

  it("shows each change with what was there before, what the bot had used, and puts it back", async () => {
    const setSemperBotMemory = vi.fn(async () => create(SetSemperBotMemoryResponseSchema, { memory: wrote }));
    await openBot({ getSemperBotMemory: async () => create(GetSemperBotMemoryResponseSchema, { memory: wrote }), setSemperBotMemory } as Partial<SemperData>);
    await section();
    const list = await screen.findByRole("list", { name: "Changes, newest first", hidden: true });
    const [last, first] = within(list).getAllByRole("listitem", { hidden: true });
    expect(last!.textContent).toContain("The bot, ");
    expect(last!.textContent).toContain("Took out: Dana owns exports.");
    expect(last!.textContent).toContain("Wrote: Mara owns exports.");
    expect(last!.textContent).toContain("In a chat that also used Tracker and the web. Words from there can end up here.");
    expect(first!.textContent).toContain("You, ");
    expect(first!.textContent).not.toContain("In a chat");
    fireEvent.click(within(last!).getByRole("button", { name: "Put it back as it was before this", hidden: true }));
    await waitFor(() => expect(setSemperBotMemory).toHaveBeenCalled());
    expect((setSemperBotMemory.mock.calls as unknown[][])[0]![0]).toMatchObject({ text: "Reports in one line.\nDana owns exports.", baseVersion: "3" });
  });

  it("keeps your words when the bot changed it meanwhile, and saves them only once you saw that", async () => {
    let memory: unknown = wrote;
    const setSemperBotMemory = vi.fn(async (req: { baseVersion?: string; text?: string }) => {
      if (req.baseVersion !== (memory as SemperBotMemory).version) throw new ConnectError("What it remembers changed while you were writing.", Code.FailedPrecondition);
      memory = { ...wrote, version: "5", text: req.text };
      return create(SetSemperBotMemoryResponseSchema, { memory: memory as typeof wrote });
    });
    await openBot({ getSemperBotMemory: async () => create(GetSemperBotMemoryResponseSchema, { memory: memory as typeof wrote }), setSemperBotMemory } as unknown as Partial<SemperData>);
    fireEvent.click(within(await section()).getByRole("button", { name: "Edit" }));
    const box = screen.getByLabelText("What it remembers, one thing a line") as HTMLTextAreaElement;
    fireEvent.change(box, { target: { value: "Reports in two lines." } });
    memory = { ...wrote, version: "4", text: "Reports in one line.\nRead up to issue 112." };
    fireEvent.click(button("Save"));
    const now4 = await screen.findByRole("list", { name: "What it says now" });
    expect(now4.textContent).toContain("Read up to issue 112.");
    expect(box.value).toBe("Reports in two lines.");
    expect(button("Save").disabled).toBe(true);
    fireEvent.click(button("Go on with mine"));
    fireEvent.click(button("Save"));
    await waitFor(() => expect(setSemperBotMemory).toHaveBeenCalledTimes(2));
    expect(setSemperBotMemory.mock.calls[1]![0]).toMatchObject({ text: "Reports in two lines.", baseVersion: "4" });
    expect((await screen.findByRole("list", { name: "Its notes" })).textContent).toBe("Reports in two lines.");
  });

  it("says which model it goes to, and who else can read it (DECISIONS 393)", async () => {
    const line = async () => (await within(await section()).findByText(/^It goes to/)).textContent;
    await openBot();
    expect(await line()).toBe("It goes to Claude Opus 5.6, at Anthropic, in every chat and run. Ask Semper, and bots that may see your other agents, can read it too.");
    cleanup();
    const here = create(ListSemperBotsResponseSchema, {
      bots: [{ id: "demo-own-1", botKey: "semper:demo-own-1", name: "scribe" }],
      model: { available: true, where: "local", model: "qwen3.5:4b", modelName: "qwen3.5:4b on this computer" },
    });
    await openBot({ listSemperBots: async () => here } as Partial<SemperData>);
    expect(await line()).toBe("It goes to qwen3.5:4b on this computer, in every chat and run. Ask Semper, and bots that may see your other agents, can read it too.");
  });

  it("does not call a new order of the lines, or an old empty note, cleared", async () => {
    const at = timestampFromDate(now);
    const memory = {
      text: "Mara owns exports.\nReports in one line.",
      version: "6",
      maxChars: 2000,
      changes: [
        { at, byPerson: true, before: "Reports in one line.\nMara owns exports." }, // moved a line
        { at, byPerson: true, added: ["Reports in one line.", "Mara owns exports."], before: "" },
        { at, byPerson: true, before: "" }, // cleared: nothing before it is kept, and nothing is after it
      ],
    };
    await openBot({ getSemperBotMemory: async () => create(GetSemperBotMemoryResponseSchema, { memory }) } as Partial<SemperData>);
    await section();
    const rows = within(await screen.findByRole("list", { name: "Changes, newest first", hidden: true })).getAllByRole("listitem", { hidden: true });
    expect(rows[0]!.textContent).toContain("Changed the order.");
    expect(within(rows[0]!).getByRole("button", { name: "Put it back as it was before this", hidden: true })).toBeTruthy();
    expect(rows[2]!.textContent).toContain("Cleared it.");
    expect(screen.getAllByText("Cleared it.")).toHaveLength(1);
  });

  it("is cleared for good, after a question", async () => {
    const data = await openBot();
    await data.setSemperBotMemory({ botId: "demo-own-1", text: "One.", baseVersion: "0" });
    const set = vi.spyOn(data, "setSemperBotMemory");
    fireEvent.click(within(await section()).getByRole("button", { name: "Write something" }));
    fireEvent.click(button("Cancel"));
    // The section reads again when the bot did something; here a save does it.
    fireEvent.click(within(await section()).getByRole("button", { name: "Write something" }));
    fireEvent.click(button("Save"));
    fireEvent.click(await screen.findByRole("button", { name: "Go on with mine" }));
    fireEvent.change(screen.getByLabelText("What it remembers, one thing a line"), { target: { value: "Two." } });
    fireEvent.click(button("Save"));
    fireEvent.click(await screen.findByRole("button", { name: "Clear" }));
    expect(screen.getByText(/cannot come back/)).toBeTruthy();
    fireEvent.click(button("Clear it"));
    await screen.findByText(/^Nothing yet. It writes down/);
    expect(set.mock.calls.at(-1)![0]).toMatchObject({ clear: true });
    expect(screen.getByText("Cleared it.")).toBeTruthy();
  });

  it("holds no more than it may, and is not there for other agents", async () => {
    await openBot();
    fireEvent.click(within(await section()).getByRole("button", { name: "Write something" }));
    fireEvent.change(screen.getByLabelText("What it remembers, one thing a line"), { target: { value: "a".repeat(2001) } });
    expect(button("Save").disabled).toBe(true);
    expect(screen.getByText("2,001 of 2,000 characters")).toBeTruthy();
  });
});
