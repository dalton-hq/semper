import { afterEach, describe, expect, it, vi } from "vitest";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import {
  AskModelSchema,
  AskSemperStreamResponseSchema,
  GetAskModelResponseSchema,
  RunState,
  SetAskModelResponseSchema,
  type AskSemperStreamResponse,
} from "../gen/semper/v1/semper_pb";
import { DEMO_NO_MODEL } from "../lib/askModel";
import type { SemperData } from "../lib/data";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

afterEach(() => window.localStorage.clear());

function renderAt(path: string, data: SemperData) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return { history, ...render(<App data={data} since={since} now={now} history={history} demo />) };
}

async function ask(text: string) {
  const el = (await screen.findByRole("textbox", { name: /^Message/ })) as HTMLTextAreaElement;
  fireEvent.change(el, { target: { value: text, selectionStart: text.length, selectionEnd: text.length } });
  fireEvent.keyDown(el, { key: "Enter" });
  return el;
}

const off = create(AskModelSchema, { available: true, where: "", sends: "Nothing leaves this computer: Semper answers from its own data by rules." });
const on = create(AskModelSchema, {
  available: true,
  where: "anthropic",
  model: "claude-sonnet-5-5",
  modelName: "Claude Sonnet 5.5",
  host: "api.anthropic.com",
  keySet: true,
  sends: "Your question and the messages and reports Semper finds for it, sent to api.anthropic.com.",
});

function withModel(model: typeof off, stream?: (text: string) => AsyncIterable<AskSemperStreamResponse>): SemperData {
  const base = demoData(now);
  return {
    ...base,
    getAskModel: async () => create(GetAskModelResponseSchema, { model }),
    ...(stream ? { askSemperStream: (req: { text?: string }) => stream(req.text ?? "") } : {}),
  } as SemperData;
}

const event = (init: MessageInitShape<typeof AskSemperStreamResponseSchema>) => create(AskSemperStreamResponseSchema, init);

describe("Ask Semper with a model (DECISIONS 159)", () => {
  it("in the demo, keeps the rules' answer and says a model answers here once set up", async () => {
    renderAt("/", demoData(now));
    await ask("who is stuck?");
    const answer = await screen.findByRole("region", { name: "Stuck now" });
    expect(within(answer).getByText(DEMO_NO_MODEL)).toBeTruthy();
    expect(within(answer).queryByRole("button", { name: "Set up a model" })).toBeNull();
  });

  it("offers a model under a rules answer, and says what leaves this computer before turning it on", async () => {
    const setAskModel = vi.fn(async () => create(SetAskModelResponseSchema, { model: on }));
    renderAt("/", { ...withModel(off), setAskModel } as SemperData);
    await ask("who is stuck?");
    const answer = await screen.findByRole("region", { name: "Stuck now" });
    fireEvent.click(within(answer).getByRole("button", { name: "Set up a model" }));
    const sheet = within(answer).getByRole("group", { name: "Set up a model for Ask Semper" });
    const sends = within(sheet).getByRole("region", { name: "What leaves this computer" });
    expect(sends.textContent).toContain("Your question and the messages and reports Semper finds for it, sent to api.anthropic.com.");
    const turnOn = within(sheet).getByRole("button", { name: "Turn on" }) as HTMLButtonElement;
    expect(turnOn.disabled).toBe(true);

    // A model on this computer: nothing leaves it.
    fireEvent.click(within(sheet).getByRole("radio", { name: /A model on this computer/ }));
    expect(sends.textContent).toContain("Nothing leaves this computer: your question and what Semper finds for it go to the model server at 127.0.0.1:11434/v1.");
    fireEvent.change(await within(sheet).findByLabelText("Address"), { target: { value: "http://192.168.1.5:11434/v1" } });
    expect(within(sheet).getByText(/Use an address on this computer/)).toBeTruthy();

    fireEvent.click(within(sheet).getByRole("radio", { name: /Claude, with your Anthropic API key/ }));
    fireEvent.click(within(sheet).getByRole("radio", { name: /Claude Haiku 5.5/ }));
    const key = within(sheet).getByLabelText("Anthropic API key") as HTMLInputElement;
    expect(key.type).toBe("password");
    fireEvent.change(key, { target: { value: " sk-ant-test-key " } });
    fireEvent.click(turnOn);
    await waitFor(() => expect(setAskModel).toHaveBeenCalledTimes(1));
    expect((setAskModel.mock.calls[0] as unknown[])[0]).toEqual({ where: "anthropic", model: "claude-haiku-5-5", apiKey: "sk-ant-test-key" });
    expect(await screen.findByText("A model answers from now on. Press Enter to ask again.")).toBeTruthy();
  });

  it("streams what the model reads and its answer, then shows the rows it rests on and who answered", async () => {
    const demo = demoData(now);
    const snap = await demo.getSnapshot({});
    const run = snap.recentRuns[0]!;
    let release: () => void = () => {};
    const held = new Promise<void>((r) => (release = r));
    const stream = vi.fn(async function* (text: string) {
      expect(text).toBe("are we working on the launch?");
      yield event({ event: { case: "progress", value: "Searching messages and reports for \"launch\"…" } });
      yield event({ event: { case: "draft", value: { text: "Yes. blog is on it." } } });
      await held;
      yield event({
        event: {
          case: "answer",
          value: {
            text: "Yes. blog drafted the launch post at 07:30.",
            sources: [{ botKey: run.botKey, text: "Drafted the launch post.", runId: run.id, runState: RunState.SUCCEEDED }],
            byline: "Answered by Claude Sonnet 5.5 from what Semper has read. About 3,200 tokens.",
            model: "claude-sonnet-5-5",
            tokens: 3200n,
            toolCalls: 2,
          },
        },
      });
    });
    const { history } = renderAt("/", withModel(on, stream));
    await waitFor(() => expect(screen.queryByText("Loading")).toBeNull());
    const el = await ask("are we working on the launch?");
    expect(document.getElementById(el.getAttribute("aria-describedby")!)?.textContent).toBe(
      "Claude Sonnet 5.5 answers from what Semper has seen, through api.anthropic.com. No agent is woken.",
    );
    const busy = await screen.findByRole("region", { name: "Semper is answering" });
    await within(busy).findByText("Yes. blog is on it.");
    release();
    const answer = await screen.findByRole("region", { name: "Semper's answer" });
    expect(within(answer).getByText("Yes. blog drafted the launch post at 07:30.")).toBeTruthy();
    expect(within(answer).getByText("Answered by Claude Sonnet 5.5 from what Semper has read. About 3,200 tokens.")).toBeTruthy();
    const sources = within(answer).getByRole("list", { name: "Sources" });
    fireEvent.click(within(sources).getByRole("link", { name: /Drafted the launch post/ }));
    await waitFor(() => expect(history.location.pathname).toBe(`/run/${run.id}`));
  });

  it("says where a row that leaves Semper goes, unless its words are that address", async () => {
    const botKey = (await demoData(now).getSnapshot({})).recentRuns[0]!.botKey;
    const stream = async function* () {
      yield event({
        event: {
          case: "answer",
          value: {
            text: "Two links.",
            sources: [
              { botKey, text: "github.com", url: "https://www.hub.com/login" },
              { botKey, text: "docs.example.com/brief", url: "https://docs.example.com/brief" },
            ],
          },
        },
      });
    };
    renderAt("/", withModel(on, stream));
    await waitFor(() => expect(screen.queryByText("Loading")).toBeNull());
    await ask("which links?");
    const sources = within(await screen.findByRole("region", { name: "Semper's answer" })).getByRole("list", { name: "Sources" });
    const hosts = within(sources).getAllByRole("link").map((a) => [a.getAttribute("href"), a.querySelector(".link-host")?.textContent ?? ""]);
    expect(hosts).toEqual([
      ["https://www.hub.com/login", "hub.com"],
      ["https://docs.example.com/brief", ""],
    ]);
  });

  it("falls back to the rules' answer when the model cannot answer, and says why", async () => {
    const demo = demoData(now);
    const rules = (await demo.askSemper({ text: "who is stuck?" })).answer!;
    const stream = async function* () {
      yield event({ event: { case: "answer", value: { local: rules, fallback: "Semper could not reach api.anthropic.com, so this is Semper's own answer." } } });
    };
    renderAt("/", withModel(on, stream));
    await waitFor(() => expect(screen.queryByText("Loading")).toBeNull());
    await ask("who is stuck?");
    const answer = await screen.findByRole("region", { name: "Stuck now" });
    expect(within(answer).getByText("Semper could not reach api.anthropic.com, so this is Semper's own answer.")).toBeTruthy();
    expect(within(answer).getAllByRole("listitem").length).toBeGreaterThan(0);
    expect(within(answer).queryByRole("button", { name: "Set up a model" })).toBeNull();
  });
});

describe("Settings, Ask Semper", () => {
  async function openAskSettings(data: SemperData) {
    renderAt("/", data);
    await screen.findByRole("list", { name: "Agents" });
    fireEvent.click(screen.getByRole("button", { name: /^Settings/ }));
    const dialog = await screen.findByRole("dialog", { name: "Settings" });
    fireEvent.click(within(dialog).getByRole("tab", { name: "Ask Semper" }));
    return dialog;
  }

  it("says what is on and what leaves this computer, and turns it off", async () => {
    const setAskModel = vi.fn(async () => create(SetAskModelResponseSchema, { model: off }));
    const dialog = await openAskSettings({ ...withModel(on), setAskModel } as SemperData);
    expect(
      await within(dialog).findByText(
        "On: Claude Sonnet 5.5, with your Anthropic API key. Your question and the messages and reports Semper finds for it, sent to api.anthropic.com.",
      ),
    ).toBeTruthy();
    expect((within(dialog).getByLabelText("Anthropic API key") as HTMLInputElement).placeholder).toBe("Set. Paste a new key to change it");
    fireEvent.click(within(dialog).getByRole("button", { name: "Turn off" }));
    await waitFor(() => expect(setAskModel).toHaveBeenCalledWith({ where: "" }));
    expect(await within(dialog).findByText(/^Off\. Ask Semper answers by rules/)).toBeTruthy();
  });

  it("in the demo, says why there is no model", async () => {
    const dialog = await openAskSettings(demoData(now));
    expect(await within(dialog).findByText(DEMO_NO_MODEL)).toBeTruthy();
    expect(within(dialog).queryByRole("group", { name: "Set up a model for Ask Semper" })).toBeNull();
  });
});
