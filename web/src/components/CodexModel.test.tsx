import { afterEach, describe, expect, it, vi } from "vitest";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient } from "@tanstack/react-query";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import {
  AskModelSchema,
  FindInstalledAgentsResponseSchema,
  InstalledAgentState,
  ListSemperBotsResponseSchema,
  SetAskModelResponseSchema,
  type InstalledAgentSchema,
} from "../gen/semper/v1/semper_pb";
import { SemperProvider, type SemperData } from "../lib/data";
import { demoData } from "../demo/snapshot";
import { today } from "../test/build";
import { AskModelSetup } from "./AskModelSetup";

// The Codex that is signed in on this computer is found, not configured
// (DECISIONS 395). It is what a bot thinks with, never an agent in a list.

type Codex = MessageInitShape<typeof InstalledAgentSchema>;

const line = "It uses the limits of your ChatGPT plan, together with your own work in Codex. No key needed.";
const ready: Codex = { where: "codex", name: "Codex", state: InstalledAgentState.READY, line };
const signedOut: Codex = { where: "codex", name: "Codex", state: InstalledAgentState.SIGNED_OUT, line: "Codex is signed out on this computer. Run codex login in a terminal, then look again." };
const missing: Codex = { where: "codex", name: "Codex", state: InstalledAgentState.MISSING, line: "Semper does not find Codex on this computer. Install it and sign in, then look again." };
const models = [
  { id: "made-up-1", name: "Made-up 1", first: true },
  { id: "made-up-1-mini", name: "Made-up 1 mini" },
];
const codexOn = { available: true, where: "codex", model: "made-up-1", modelName: "Codex (made-up-1)", host: "OpenAI" };

function show(codex: Codex | undefined | (() => Codex), model: MessageInitShape<typeof AskModelSchema> = { available: true }, bots: { name: string; web?: boolean }[] = []) {
  const findInstalledAgents = vi.fn(async () => {
    const c = typeof codex === "function" ? codex() : codex;
    return create(FindInstalledAgentsResponseSchema, { agents: c ? [c] : [] });
  });
  const setAskModel = vi.fn(async (_req: unknown) => create(SetAskModelResponseSchema, { model: codexOn }));
  const data = { ...demoData(new Date()), findInstalledAgents, setAskModel, listSemperBots: async () => create(ListSemperBotsResponseSchema, { bots }) } as unknown as SemperData;
  render(
    <SemperProvider data={data} since={new Date()} queryClient={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <AskModelSetup model={create(AskModelSchema, model)} forBots />
    </SemperProvider>,
  );
  return { findInstalledAgents, setAskModel };
}

const codex = () => screen.findByRole("radio", { name: /^Codex/ }) as Promise<HTMLInputElement>;
const turnOn = () => screen.getByRole("button", { name: /^(Turn on|Save)$/ }) as HTMLButtonElement;
const order = () => screen.getAllByRole("radio").map((r) => r.closest("label")!.textContent!.split(/[,.]/)[0]);
const leaves = () => screen.getByRole("region", { name: "What leaves this computer" }).textContent;

afterEach(cleanup);

describe("The Codex on this computer", () => {
  it("is found, picked first, and on with one click", async () => {
    const { setAskModel } = show(ready);
    expect((await codex()).checked).toBe(true);
    expect(screen.getByText("Codex, signed in on this computer")).toBeTruthy();
    expect(screen.getByText(line)).toBeTruthy();
    expect(order()[0]).toBe("Codex");
    expect(screen.queryByRole("textbox")).toBeNull();
    expect(screen.queryByLabelText("Anthropic API key")).toBeNull();
    expect(leaves()).toContain("sent to OpenAI by the Codex on this computer while it works.");
    expect(leaves()).toContain("It uses the account Codex is signed in with.");
    expect(screen.getByText(/Your bot stays in Semper, asks you before it changes anything/)).toBeTruthy();
    fireEvent.click(turnOn());
    await waitFor(() => expect(setAskModel).toHaveBeenCalledWith({ where: "codex", model: "" }));
  });

  it("does not take the place of what is on, or of a key half typed", async () => {
    show(ready, { available: true, where: "anthropic", model: "claude-sonnet-5-5", keySet: true });
    expect((await codex()).checked).toBe(false);
    cleanup();
    let find = (_: Codex) => {};
    const data = {
      ...demoData(new Date()),
      findInstalledAgents: () => new Promise((done) => (find = (c) => done(create(FindInstalledAgentsResponseSchema, { agents: [c] })))),
      listSemperBots: async () => create(ListSemperBotsResponseSchema, {}),
    } as unknown as SemperData;
    render(
      <SemperProvider data={data} since={new Date()} queryClient={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
        <AskModelSetup model={create(AskModelSchema, { available: true })} forBots />
      </SemperProvider>,
    );
    fireEvent.change(screen.getByLabelText("Anthropic API key"), { target: { value: "sk-ant-ma" } });
    find(ready);
    expect((await codex()).checked).toBe(false);
    expect((screen.getByLabelText("Anthropic API key") as HTMLInputElement).value).toBe("sk-ant-ma");
  });

  it("signed out, says the command that signs in, and looks again", async () => {
    let now = signedOut;
    const { findInstalledAgents } = show(() => now);
    const radio = await codex();
    expect(radio.checked).toBe(false);
    expect(order().at(-1)).toBe("Codex");
    expect(screen.getAllByText(signedOut.line!)).toHaveLength(1);
    fireEvent.click(radio);
    expect(screen.getAllByText(signedOut.line!)).toHaveLength(1); // once, next to the button
    expect(turnOn().disabled).toBe(true);
    now = ready;
    fireEvent.click(screen.getByRole("button", { name: "Look again" }));
    await waitFor(() => expect(turnOn().disabled).toBe(false));
    expect(findInstalledAgents).toHaveBeenCalledTimes(2);
    expect(order()[0]).toBe("Codex");
  });

  it("not here, says so only when you ask for it", async () => {
    show(missing);
    const radio = await codex();
    expect(order().at(-1)).toBe("Codex");
    expect(screen.queryByText(missing.line!)).toBeNull();
    fireEvent.click(radio);
    expect(screen.getByText(missing.line!)).toBeTruthy();
    expect(turnOn().disabled).toBe(true);
  });

  it("is not offered by a Semper that does not know it", async () => {
    show(undefined);
    await screen.findByText(/Claude, with your Anthropic API key/);
    expect(screen.queryByRole("radio", { name: /^Codex/ })).toBeNull();
  });

  it("once on, lists its models, with the one that is on also when it is gone", async () => {
    const { setAskModel } = show({ ...ready, models }, codexOn);
    const pick = (await screen.findByRole("combobox", { name: "Model" })) as HTMLSelectElement;
    expect([...pick.options].map((o) => o.text)).toEqual(["Made-up 1, Codex's first choice", "Made-up 1 mini"]);
    expect(pick.value).toBe("made-up-1");
    fireEvent.change(pick, { target: { value: "made-up-1-mini" } });
    fireEvent.click(turnOn());
    await waitFor(() => expect(setAskModel).toHaveBeenCalledWith({ where: "codex", model: "made-up-1-mini" }));
    cleanup();
    show({ ...ready, models }, { ...codexOn, model: "made-up-0" });
    expect(((await screen.findByRole("combobox", { name: "Model" })) as HTMLSelectElement).selectedOptions[0]!.text).toBe("made-up-0, not offered now");
  });

  it("says what moves with your bots, and that the web does not", async () => {
    show(ready, { available: true, where: "anthropic", model: "claude-sonnet-5-5", keySet: true }, [{ name: "scribe", web: true }]);
    fireEvent.click(await codex());
    await waitFor(() => expect(leaves()).toContain("Your bots' chats go on with Codex: what was said in them goes to OpenAI"));
    expect(leaves()).toContain("Files you sent to Claude do not.");
    expect(leaves()).toContain("Bots that use the web do without it: that runs at Anthropic.");
  });

  it("says that the Anthropic key goes, before you leave Claude or turn it off", async () => {
    const gone = "Semper removes your Anthropic API key from your keychain. To go back to Claude, paste it again.";
    show(ready, { available: true, where: "anthropic", model: "claude-sonnet-5-5", keySet: true });
    const radio = await codex();
    expect(screen.queryByText(gone)).toBeNull(); // staying with Claude keeps it
    expect(screen.getByText(/Turning Claude off removes it\./)).toBeTruthy();
    fireEvent.click(radio);
    expect(screen.getByText(gone)).toBeTruthy();
    fireEvent.click(screen.getByRole("radio", { name: /^A model on this computer/ }));
    expect(screen.getByText(gone)).toBeTruthy();
    cleanup();
    show(ready); // no key: nothing to say
    await codex();
    expect(screen.queryByText(gone)).toBeNull();
    fireEvent.click(screen.getByRole("radio", { name: /^Claude/ }));
    expect(screen.queryByText(/Turning Claude off removes it/)).toBeNull();
  });
});

const now = today(9, 4);

describe("New bot with the Codex on this computer", () => {
  it("goes from nothing set up to a bot, with a name, a job and one click", async () => {
    let on = false;
    const saveSemperBot = vi.fn(async () => ({}));
    const data = {
      ...demoData(now),
      findInstalledAgents: async () => create(FindInstalledAgentsResponseSchema, { agents: [ready] }),
      setAskModel: async () => {
        on = true;
        return create(SetAskModelResponseSchema, { model: codexOn });
      },
      listSemperBots: async () => create(ListSemperBotsResponseSchema, { model: on ? codexOn : { available: false }, defaultDailyTokens: 500_000n }),
      saveSemperBot,
    } as unknown as SemperData;
    render(<App data={data} since={now} now={now} demo history={createMemoryHistory({ initialEntries: ["/bots/new"] })} />);
    const sheet = await screen.findByRole("group", { name: "Set up a model for your bots" });
    await within(sheet).findByText("Codex, signed in on this computer");
    fireEvent.click(within(sheet).getByRole("button", { name: "Turn on" }));
    expect(await screen.findByText("Codex (made-up-1), up to 500,000 tokens a day")).toBeTruthy();
    expect(screen.queryByRole("group", { name: "Set up a model for your bots" })).toBeNull();
    expect(screen.queryByRole("checkbox", { name: "The web" })).toBeNull(); // it runs at Anthropic
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "triage" } });
    fireEvent.change(screen.getByLabelText("Job"), { target: { value: "Read our open issues." } });
    fireEvent.click(screen.getByRole("button", { name: "Make the bot" }));
    await waitFor(() => expect(saveSemperBot).toHaveBeenCalledTimes(1));
    expect((saveSemperBot.mock.calls as unknown[][])[0]![0]).toMatchObject({ bot: { name: "triage", model: "", web: false } });
  });
});
