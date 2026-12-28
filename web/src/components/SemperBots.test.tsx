import { afterEach, describe, expect, it, vi } from "vitest";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { DEMO_BOTS_NOTE } from "../demo/semperBots";
import { demoData } from "../demo/snapshot";
import {
  AskModelSchema,
  BotConnectorSchema,
  BotConnectorState,
  GetProviderStatusResponseSchema,
  GetRunResponseSchema,
  GetSnapshotResponseSchema,
  InterruptKind,
  InterruptSchema,
  InterruptState,
  ListRunsResponseSchema,
  ListSemperBotsResponseSchema,
  MessageRole,
  ProviderHealth,
  ProviderStatusSchema,
  SetAskModelResponseSchema,
  SignInBotConnectorResponseSchema,
} from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { message, run, today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

afterEach(() => {
  vi.restoreAllMocks();
  window.localStorage.clear();
});

function renderAt(path: string, data: SemperData = demoData(now)) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return { history, ...render(<App data={data} since={since} now={now} history={history} demo />) };
}

const type = (label: string | RegExp, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });
const button = (name: string | RegExp) => screen.getByRole("button", { name }) as HTMLButtonElement;

/** A Semper whose bots answer with these. */
function withBots(setup: MessageInitShape<typeof ListSemperBotsResponseSchema>, more: Partial<SemperData> = {}): SemperData {
  return { ...demoData(now), listSemperBots: async () => create(ListSemperBotsResponseSchema, setup), ...more } as SemperData;
}

const claude = { available: true, where: "anthropic", modelName: "Claude Sonnet 5.5", host: "api.anthropic.com", keySet: true };
const models = [{ id: "claude-opus-5-6", name: "Claude Opus 5.6", line: "The best judgment. Costs the most." }];

/** Makes "triage" with the demo's tracker, on weekdays, and waits for its page. */
async function makeTriage(data: SemperData) {
  const at = renderAt("/bots/new", data);
  await screen.findByRole("form", { name: "New bot" });
  type("Name", "triage");
  type("Job", "Read our open issues each morning.");
  fireEvent.click(screen.getByRole("radio", { name: "On a schedule too" }));
  fireEvent.change(screen.getByLabelText("Runs"), { target: { value: "weekdays" } });
  fireEvent.click(screen.getByRole("checkbox", { name: "Tracker" }));
  await waitFor(() => expect(button("Make the bot").disabled).toBe(false));
  fireEvent.click(button("Make the bot"));
  await screen.findByRole("heading", { level: 1, name: "triage" });
  return at;
}

describe("New bot (DECISIONS 339)", () => {
  it("is one click from the sidebar, and from the jump box", async () => {
    const { history } = renderAt("/");
    fireEvent.click(await screen.findByRole("link", { name: "New bot" }));
    expect(await screen.findByRole("heading", { level: 1, name: "New bot" })).toBeTruthy();
    expect(history.location.pathname).toBe("/bots/new");
    expect(screen.getByText(/It asks you before it changes anything, and it cannot touch your files/)).toBeTruthy();
    // The demo says who answers.
    expect(screen.getByText(DEMO_BOTS_NOTE)).toBeTruthy();
  });

  it("is offered to someone who has no bots anywhere", async () => {
    const data = { ...demoData(now), getSnapshot: async () => create(GetSnapshotResponseSchema, {}) } as SemperData;
    renderAt("/", data);
    const first = await screen.findByRole("region", { name: "Nothing is connected yet" });
    expect(within(first).getByRole("link", { name: "New bot" }).getAttribute("href")).toBe("/bots/new");
  });

  it("needs only a name and a job, and starts with nothing it may use", async () => {
    const data = demoData(now);
    const save = vi.spyOn(data, "saveSemperBot");
    const { history } = renderAt("/bots/new", data);
    await screen.findByRole("form", { name: "New bot" });
    expect(button("Make the bot").disabled).toBe(true);
    type("Name", "scribe");
    expect(button("Make the bot").disabled).toBe(true);
    type("Job", "Turn my notes into a weekly summary.");
    for (const box of screen.getAllByRole("checkbox") as HTMLInputElement[]) expect(box.checked).toBe(false);
    expect(screen.getByText("Claude Opus 5.6, up to 500,000 tokens a day")).toBeTruthy();
    fireEvent.click(button("Make the bot"));

    // Its page opens once Semper lists it.
    expect(await screen.findByRole("heading", { level: 1, name: "scribe" })).toBeTruthy();
    expect(decodeURIComponent(history.location.pathname)).toBe("/agent/semper:demo-own-1");
    expect(save.mock.calls[0]![0]).toMatchObject({
      baseVersion: "",
      bot: { id: "", name: "scribe", schedule: "", timeZone: "", web: false, seesBots: false, connectorIds: [], model: "claude-opus-5-6", dailyTokens: 500_000n },
    });
  });

  it("runs on a schedule picked in words, with the next runs before saving", async () => {
    const data = demoData(now);
    const save = vi.spyOn(data, "saveSemperBot");
    await makeTriage(data);
    expect(save.mock.calls[0]![0]).toMatchObject({ bot: { schedule: "0 9 * * 1-5", connectorIds: ["bc_demo_tracker"] } });
    expect((save.mock.calls[0]![0] as { bot: { timeZone: string } }).bot.timeZone).not.toBe("");
  });

  it("waits for a schedule that is right", async () => {
    renderAt("/bots/new");
    await screen.findByRole("form", { name: "New bot" });
    type("Name", "triage");
    type("Job", "Read our open issues.");
    fireEvent.click(screen.getByRole("radio", { name: "On a schedule too" }));
    expect(await screen.findByRole("list", { name: "Next 5 runs" })).toBeTruthy();
    fireEvent.change(screen.getByLabelText("Runs"), { target: { value: "cron" } });
    fireEvent.change(screen.getByLabelText("Cron"), { target: { value: "0 25 * * *" } });
    expect(await screen.findByText(/The hour "25" is out of range/)).toBeTruthy();
    expect(button("Make the bot").disabled).toBe(true);
    // Back to no schedule: nothing holds it.
    fireEvent.click(screen.getByRole("radio", { name: "When I write to it" }));
    expect(button("Make the bot").disabled).toBe(false);
  });

  it("says why a bot was refused, and keeps what you wrote", async () => {
    const saveSemperBot = vi.fn(async () => {
      throw new ConnectError("You have a bot with this name already. Give this one another.", Code.FailedPrecondition);
    });
    renderAt("/bots/new", { ...demoData(now), saveSemperBot } as SemperData);
    await screen.findByRole("form", { name: "New bot" });
    type("Name", "triage");
    type("Job", "Read our open issues.");
    fireEvent.click(button("Make the bot"));
    expect((await screen.findByRole("alert")).textContent).toBe("You have a bot with this name already. Give this one another.");
    expect((screen.getByLabelText("Job") as HTMLTextAreaElement).value).toBe("Read our open issues.");
  });

  it("asks for a model first when there is none, and says what leaves this computer", async () => {
    let set = false;
    const setAskModel = vi.fn(async () => {
      set = true;
      return create(SetAskModelResponseSchema, { model: create(AskModelSchema, claude) });
    });
    const data = {
      ...demoData(now),
      setAskModel,
      listSemperBots: async () =>
        create(
          ListSemperBotsResponseSchema,
          set ? { model: claude, models, defaultModel: models[0]!.id, defaultDailyTokens: 500_000n, webAvailable: true } : { model: { available: false }, defaultDailyTokens: 500_000n },
        ),
    } as SemperData;
    renderAt("/bots/new", data);
    const sheet = await screen.findByRole("group", { name: "Set up a model for your bots" });
    expect(within(sheet).getByRole("region", { name: "What leaves this computer" }).textContent).toContain(
      "Each bot's job, its notes, its chats with the files you attach, and what its tools return, sent to api.anthropic.com while it works.",
    );
    // What is written already stays while the model is set up.
    type("Name", "triage");
    type("Job", "Read our open issues.");
    expect(button("Make the bot").disabled).toBe(true);
    expect(screen.queryByRole("checkbox", { name: "The web" })).toBeNull();
    fireEvent.change(within(sheet).getByLabelText("Anthropic API key"), { target: { value: "sk-ant-made-up" } });
    fireEvent.click(within(sheet).getByRole("button", { name: "Turn on" }));
    await waitFor(() => expect(screen.queryByRole("group", { name: "Set up a model for your bots" })).toBeNull());
    expect((screen.getByLabelText("Name") as HTMLInputElement).value).toBe("triage");
    expect(screen.getByRole("checkbox", { name: "The web" })).toBeTruthy();
    expect(button("Make the bot").disabled).toBe(false);
    expect(document.body.textContent).not.toContain("sk-ant-made-up");
  });

  it("offers no Claude model and no web to bots on a local model", async () => {
    renderAt("/bots/new", withBots({ model: { available: true, where: "local", modelName: "llama3.1" }, defaultDailyTokens: 500_000n }));
    await screen.findByRole("form", { name: "New bot" });
    expect(screen.getByText("llama3.1, up to 500,000 tokens a day")).toBeTruthy();
    expect(screen.queryByLabelText("Model")).toBeNull();
    expect(screen.queryByRole("checkbox", { name: "The web" })).toBeNull();
  });

  it("says so in a Semper without bots of its own", async () => {
    const listSemperBots = async () => {
      throw new ConnectError("no", Code.Unimplemented);
    };
    renderAt("/bots/new", { ...demoData(now), listSemperBots } as unknown as SemperData);
    expect(await screen.findByText("This Semper has no bots of its own.")).toBeTruthy();
  });
});

describe("A connector for a bot (DECISIONS 341, 342)", () => {
  it("is added from the form, picked for this bot, and its token is not kept", async () => {
    const data = demoData(now);
    const add = vi.spyOn(data, "addBotConnector");
    renderAt("/bots/new", data);
    await screen.findByRole("form", { name: "New bot" });
    fireEvent.click(button("Add a connector"));
    const form = screen.getByRole("group", { name: "Add a connector" });
    fireEvent.change(within(form).getByLabelText("Name"), { target: { value: "Notes" } });
    fireEvent.change(within(form).getByLabelText("Address"), { target: { value: "https://notes.example.com/mcp" } });
    const token = within(form).getByLabelText("Token (optional)") as HTMLInputElement;
    expect(token.type).toBe("password");
    fireEvent.change(token, { target: { value: "made-up-token" } });
    // Enter adds the connector. It never makes the bot.
    fireEvent.keyDown(token, { key: "Enter" });
    const box = (await screen.findByRole("checkbox", { name: "Notes" })) as HTMLInputElement;
    expect(box.checked).toBe(true);
    expect(add).toHaveBeenCalledWith({ name: "Notes", url: "https://notes.example.com/mcp", token: "made-up-token" });
    expect(document.body.innerHTML).not.toContain("made-up-token");
    expect(screen.getAllByText("4 tools. It asks you before 2 of them.")).toHaveLength(2);
  });

  it("is picked by name from the services Semper knows (DECISIONS 351)", async () => {
    const data = demoData(now);
    const add = vi.spyOn(data, "addBotConnector");
    renderAt("/bots/new", data);
    await screen.findByRole("form", { name: "New bot" });
    fireEvent.click(button("Add a connector"));
    const form = screen.getByRole("group", { name: "Add a connector" });
    const at = within(form);
    const adds = at.getByRole("button", { name: "Add it" }) as HTMLButtonElement;

    // One with its own sign-in: nothing left to fill in.
    fireEvent.click(at.getByRole("button", { name: "Linear" }));
    expect(at.getByRole("button", { name: "Linear", pressed: true })).toBeTruthy();
    expect(at.getByText("Linear asks you to sign in, in your browser. You do that next.")).toBeTruthy();
    expect(at.queryByRole("textbox", { name: /Token/ })).toBeNull();
    expect(document.activeElement).toBe(adds);

    // A token typed for another address is gone, and never goes to this one.
    fireEvent.change(at.getByLabelText("Address"), { target: { value: "https://notes.example.com/mcp" } });
    fireEvent.change(at.getByLabelText("Token (optional)"), { target: { value: "for-notes" } });
    fireEvent.click(at.getByRole("button", { name: "Linear" }));
    fireEvent.change(at.getByLabelText("Address"), { target: { value: "https://notes.example.com/mcp" } });
    expect((at.getByLabelText("Token (optional)") as HTMLInputElement).value).toBe("");

    // One with a token: it cannot be added without.
    fireEvent.click(at.getByRole("button", { name: "GitHub" }));
    const token = at.getByLabelText("Token") as HTMLInputElement;
    expect(document.activeElement).toBe(token);
    expect(adds.disabled).toBe(true);
    fireEvent.change(token, { target: { value: "made-up-token" } });
    fireEvent.click(adds);
    await screen.findByRole("checkbox", { name: "GitHub" });
    expect(add).toHaveBeenCalledWith({ name: "GitHub", url: "https://api.githubcopilot.com/mcp/", token: "made-up-token" });
  });

  // Make the bot, with a connector picked or still being checked: the bot was
  // made without it, and nothing said so (DECISIONS 367).
  it("goes with the bot, also when you make the bot before it is added", async () => {
    const data = demoData(now);
    const save = vi.spyOn(data, "saveSemperBot");
    const add = vi.spyOn(data, "addBotConnector");
    renderAt("/bots/new", data);
    await screen.findByRole("form", { name: "New bot" });
    type("Name", "scribe");
    type("Job", "Look things up.");
    fireEvent.click(button("Add a connector"));
    const at = within(screen.getByRole("group", { name: "Add a connector" }));
    fireEvent.click(at.getByRole("button", { name: "DeepWiki" }));
    fireEvent.click(at.getByRole("button", { name: "Add it" })); // still being checked
    fireEvent.click(button("Make the bot"));
    expect(button("Making it").disabled).toBe(true);
    expect(await screen.findByRole("heading", { level: 1, name: "scribe" })).toBeTruthy();
    expect(add).toHaveBeenCalledTimes(1);
    const { id } = await add.mock.results[0]!.value.then((r: { connector: { id: string } }) => r.connector);
    expect(save).toHaveBeenCalledTimes(1);
    expect(save.mock.calls[0]![0]).toMatchObject({ bot: { connectorIds: [id] } });
  });

  it("says what a half-added one needs, and makes no bot without it", async () => {
    const data = demoData(now);
    const save = vi.spyOn(data, "saveSemperBot");
    const add = vi.spyOn(data, "addBotConnector");
    renderAt("/bots/new", data);
    await screen.findByRole("form", { name: "New bot" });
    type("Name", "scribe");
    type("Job", "Look things up.");
    fireEvent.click(button("Add a connector"));
    const at = within(screen.getByRole("group", { name: "Add a connector" }));
    fireEvent.click(at.getByRole("button", { name: "GitHub" }));
    fireEvent.click(button("Make the bot"));
    expect((await screen.findByRole("alert")).textContent).toBe("GitHub is not added yet: it needs a token. Fill it in, or cancel the connector.");
    expect(document.activeElement).toBe(at.getByLabelText("Token"));

    // One that cannot be reached: its reason stands, and no bot is made.
    add.mockRejectedValueOnce(new ConnectError("Semper could not reach notes.example.com.", Code.Unavailable));
    fireEvent.change(at.getByLabelText("Address"), { target: { value: "https://notes.example.com/mcp" } });
    expect(screen.queryByRole("alert")).toBeNull();
    fireEvent.click(button("Make the bot"));
    expect((await screen.findByRole("alert")).textContent).toBe("Semper could not reach notes.example.com.");
    await waitFor(() => expect(button("Make the bot").disabled).toBe(false));
    expect(save).not.toHaveBeenCalled();

    // Cancelled, or left empty: the bot goes without.
    fireEvent.click(at.getByRole("button", { name: "Cancel" }));
    fireEvent.click(button("Add a connector"));
    fireEvent.click(button("Make the bot"));
    expect(await screen.findByRole("heading", { level: 1, name: "scribe" })).toBeTruthy();
    expect(save.mock.calls[0]![0]).toMatchObject({ bot: { connectorIds: [] } });
  });

  it("asks you to sign in before the bot is made, or lets you do it later", async () => {
    const data = demoData(now);
    const save = vi.spyOn(data, "saveSemperBot");
    renderAt("/bots/new", data);
    await screen.findByRole("form", { name: "New bot" });
    type("Name", "scribe");
    type("Job", "Look things up.");
    fireEvent.click(button("Add a connector"));
    const at = within(screen.getByRole("group", { name: "Add a connector" }));
    fireEvent.change(at.getByLabelText("Name"), { target: { value: "Desk" } });
    fireEvent.change(at.getByLabelText("Address"), { target: { value: "https://sign-in.example.com/mcp" } });
    fireEvent.click(button("Make the bot"));
    expect(await screen.findByText("Desk needs you to sign in. Do that first, or make the bot now and sign in later.")).toBeTruthy();
    expect(save).not.toHaveBeenCalled();
    fireEvent.click(button("Make the bot"));
    expect(await screen.findByRole("heading", { level: 1, name: "scribe" })).toBeTruthy();
    expect((save.mock.calls[0]![0] as { bot: { connectorIds: string[] } }).bot.connectorIds).toHaveLength(1);
  });

  it("signs in in the browser, and sees by itself when that is done", async () => {
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    renderAt("/bots/new");
    await screen.findByRole("form", { name: "New bot" });
    fireEvent.click(button("Add a connector"));
    const form = screen.getByRole("group", { name: "Add a connector" });
    fireEvent.change(within(form).getByLabelText("Name"), { target: { value: "Desk" } });
    fireEvent.change(within(form).getByLabelText("Address"), { target: { value: "https://sign-in.example.com/mcp" } });
    fireEvent.click(within(form).getByRole("button", { name: "Add it" }));
    expect(await screen.findByText("Needs you to sign in")).toBeTruthy();
    fireEvent.click(button("Sign in"));
    await waitFor(() => expect(open).toHaveBeenCalledWith("https://sign-in.example.com/authorize", "_blank", "noopener,noreferrer"));
    expect(screen.getByRole("link", { name: "open the sign-in page" }).getAttribute("href")).toBe("https://sign-in.example.com/authorize");
    await waitFor(() => expect(screen.queryByText("Needs you to sign in")).toBeNull(), { timeout: 4_000 });
  });

  it("never opens a sign-in page with an unsafe address", async () => {
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    const c = create(BotConnectorSchema, { id: "c1", name: "Desk", url: "https://desk.example.com/mcp", auth: "oauth", state: BotConnectorState.SIGNED_OUT, why: "Desk asks you to sign in." });
    renderAt("/settings", withBots({ model: claude, models, connectors: [c] }, { signInBotConnector: async () => create(SignInBotConnectorResponseSchema, { url: "javascript:alert(1)" }) }));
    fireEvent.click(await screen.findByRole("tab", { name: "Semper bots" }));
    fireEvent.click(await screen.findByRole("button", { name: "Sign in" }));
    expect(await screen.findByText(/no safe address/)).toBeTruthy();
    expect(open).not.toHaveBeenCalled();
    expect(document.querySelector('a[href^="javascript"]')).toBeNull();
  });
});

describe("A bot of your own, once made", () => {
  it("does its job on one click", async () => {
    const data = demoData(now);
    const send = vi.spyOn(data, "sendPrompt");
    await makeTriage(data);
    expect(await screen.findByRole("heading", { level: 2, name: "triage is ready" })).toBeTruthy();
    fireEvent.click(button("Do its job now"));
    // It goes like any message: held for a moment, and it can be taken back.
    fireEvent.click(await screen.findByRole("button", { name: "Send now" }));
    await waitFor(() => expect(send).toHaveBeenCalled());
    expect(send).toHaveBeenCalledWith(expect.objectContaining({ text: "Do your job now.", chatId: "" }));
  });

  // The button went away with the first run: after that you had to know the words.
  it("does it again on one click, any time it is quiet", async () => {
    const data = demoData(now, { acceptDelayMs: 1, replyDelayMs: 5 });
    const send = vi.spyOn(data, "sendPrompt");
    await makeTriage(data);
    fireEvent.click(await screen.findByRole("button", { name: "Do its job now" }));
    fireEvent.click(await screen.findByRole("button", { name: "Send now" }));
    await waitFor(() => expect(screen.queryByRole("heading", { name: "triage is ready" })).toBeNull());
    fireEvent.click(await screen.findByRole("button", { name: "Do its job now" }, { timeout: 5_000 }));
    fireEvent.click(await screen.findByRole("button", { name: "Send now" }));
    await waitFor(() => expect(send).toHaveBeenCalledTimes(2));
    expect(send).toHaveBeenLastCalledWith(expect.objectContaining({ text: "Do your job now.", chatId: "" }));
    // Something typed: the box is for that.
    fireEvent.change(screen.getByRole("textbox", { name: "Message triage" }), { target: { value: "Hi" } });
    expect(screen.queryByRole("button", { name: "Do its job now" })).toBeNull();
  });

  it.each([
    ["stays after a run that failed", InterruptKind.FAILED_RUN, true],
    ["waits while a question does", InterruptKind.QUESTION, false],
  ])("Do its job now %s", async (_, kind, there) => {
    const base = demoData(now);
    const own = run("own", { summary: "It was cut off.", opened: today(9, 0), closed: today(9, 2) });
    own.botKey = "semper:demo-own-1";
    const data = {
      ...base,
      listRuns: async (req) => (req.botKey === own.botKey ? create(ListRunsResponseSchema, { runs: [own] }) : base.listRuns(req)),
      getSnapshot: async (req) => {
        const snap = await base.getSnapshot(req);
        snap.recentRuns.push(own);
        snap.interrupts.push(create(InterruptSchema, { id: "int_own", botKey: own.botKey, runId: own.id, kind, state: InterruptState.OPEN, title: "Which one?" }));
        return snap;
      },
    } as SemperData;
    await makeTriage(data);
    await waitFor(() => expect(document.querySelector("section.run")).not.toBeNull());
    await waitFor(() => expect(screen.queryByRole("button", { name: "Do its job now" }) !== null).toBe(there));
    expect(screen.queryByRole("button", { name: "Suggest tasks" })).toBeNull();
  });

  it("says in Details how it is set, and changes from there", async () => {
    const data = demoData(now);
    const save = vi.spyOn(data, "saveSemperBot");
    const { history } = await makeTriage(data);
    fireEvent.click(button("Details"));
    const about = await screen.findByRole("complementary", { name: "triage details" });
    expect(within(about).getByText("Your own bot, in Semper")).toBeTruthy();
    const set = await within(about).findByRole("list", { name: "How it is set" });
    expect(within(set).getByText(/^Every weekday at 09:00\. Next /)).toBeTruthy();
    expect(within(set).getByText("Claude Opus 5.6")).toBeTruthy();
    expect(within(set).getByText("Tracker")).toBeTruthy();
    expect(within(set).getByText("Daily limit").parentElement!.textContent).toMatch(/^Daily limit0 of 500,000 tokens today\. .*its cache is not counted/);

    fireEvent.click(within(about).getByRole("link", { name: "Edit" }));
    await screen.findByRole("form", { name: "Edit triage" });
    expect((screen.getByLabelText("Job") as HTMLTextAreaElement).value).toBe("Read our open issues each morning.");
    expect((screen.getByRole("checkbox", { name: "Tracker" }) as HTMLInputElement).checked).toBe(true);
    fireEvent.click(screen.getByRole("radio", { name: "When I write to it" }));
    fireEvent.click(button("Save"));
    await waitFor(() => expect(decodeURIComponent(history.location.pathname)).toBe("/agent/semper:demo-own-1"));
    expect(save.mock.calls[1]![0]).toMatchObject({ baseVersion: "1", bot: { id: "demo-own-1", schedule: "", timeZone: "" } });
  });

  it("says what it did in full where it said it, once, and infers nothing", async () => {
    const base = demoData(now);
    const own = run("own", { summary: "Two issues are open.", opened: today(9, 0), closed: today(9, 2) });
    own.id = "run_own";
    own.botKey = "semper:demo-own-1";
    const said = [
      message(own.id, "s1:1", MessageRole.USER, "What is open?", today(9, 0)),
      message(own.id, "s1:2", MessageRole.BOT, "Two issues are open.\n\nTRK-101 is with Mara.", today(9, 2)),
    ];
    const data = {
      ...base,
      listRuns: async (req) => (req.botKey === own.botKey ? create(ListRunsResponseSchema, { runs: [own] }) : base.listRuns(req)),
      getRun: async (req) => (req.runId === own.id ? create(GetRunResponseSchema, { run: own, messages: said }) : base.getRun(req)),
    } as SemperData;
    await makeTriage(data);
    expect(await screen.findByText("TRK-101 is with Mara.")).toBeTruthy();
    const shown = document.querySelector<HTMLElement>("section.run")!;
    expect(within(shown).getByText("reported back")).toBeTruthy();
    expect(within(shown).getAllByText("Two issues are open.")).toHaveLength(1);
    expect(within(shown).queryByText("inferred")).toBeNull();
    expect(within(shown).queryByText("reported")).toBeNull();
  });

  it("has deadlines met by any message, since it names none in a report", async () => {
    await makeTriage(demoData(now));
    fireEvent.click(button("Details"));
    fireEvent.click(await screen.findByRole("button", { name: "Add a deadline" }));
    const form = screen.getByRole("form", { name: "Add a deadline" });
    expect(within(form).getByText("Any message from triage.")).toBeTruthy();
    expect(within(form).queryByRole("radio", { name: "A report" })).toBeNull();
  });

  it("is archived after a question, says so on its page, and comes back", async () => {
    await makeTriage(demoData(now));
    fireEvent.click(button("Details"));
    fireEvent.click(await screen.findByRole("button", { name: "Archive" }));
    expect(screen.getByText(/It stops now, and its schedule with it\. Its chats stay/)).toBeTruthy();
    fireEvent.click(button("Archive it"));
    expect(await screen.findByText("You archived triage, so it cannot get messages.")).toBeTruthy();
    expect(screen.getByText("You archived it before its first run.")).toBeTruthy();
    fireEvent.click((await screen.findAllByRole("button", { name: "Take it back" }))[0]!);
    expect(await screen.findByRole("textbox", { name: /^Message triage/ })).toBeTruthy();
  });

  it("is not a connection in the sidebar's foot, unless something is wrong", async () => {
    const base = demoData(now);
    let health = ProviderHealth.OK;
    const getProviderStatus = async (req: Parameters<SemperData["getProviderStatus"]>[0]) => {
      const st = await base.getProviderStatus(req);
      return create(GetProviderStatusResponseSchema, { ...st, providers: [...st.providers, create(ProviderStatusSchema, { provider: "semper", health, credentialSource: "semper" })] });
    };
    const first = renderAt("/", { ...base, getProviderStatus } as SemperData);
    const conns = await screen.findByRole("list", { name: "Connections" });
    expect(within(conns).queryByText("Semper")).toBeNull();
    first.unmount();
    health = ProviderHealth.DEGRADED;
    renderAt("/", { ...base, getProviderStatus } as SemperData);
    expect(await screen.findByRole("button", { name: "Semper: slow to answer" })).toBeTruthy();
  });

  it("has its settings only when Semper runs it", async () => {
    renderAt("/agent/grokbot:demo-blog/edit");
    expect(await screen.findByText("This is not a bot Semper runs, so its settings are in its own app.")).toBeTruthy();
  });
});

describe("Settings, Semper bots", () => {
  it("lists your bots and connectors, and what each tool asks", async () => {
    const data = demoData(now);
    const set = vi.spyOn(data, "setBotConnector");
    await makeTriage(data);
    fireEvent.click(button(/^Settings/));
    fireEvent.click(await screen.findByRole("tab", { name: "Semper bots" }));
    const bots = await screen.findByRole("list", { name: "Your bots" });
    expect(within(bots).getByRole("link", { name: "triage" })).toBeTruthy();
    expect(within(bots).getByText("Uses: Tracker")).toBeTruthy();
    const card = screen.getByRole("group", { name: "Tracker" });
    expect(within(card).getByText("tracker.example.com. Used by triage.")).toBeTruthy();
    const tools = within(card).getByRole("list", { name: "Tracker's tools", hidden: true });
    expect([...tools.querySelectorAll("li")].map((li) => li.textContent)).toEqual(["List issuesonly reads", "Read an issueonly reads", "Add a commentasks first", "Close an issueasks first"]);

    fireEvent.click(within(card).getByRole("checkbox", { name: /Ask me before every tool/ }));
    expect(await within(card).findByText("4 tools. It asks you before each one.")).toBeTruthy();
    expect(set).toHaveBeenCalledWith({ connectorId: "bc_demo_tracker", askAll: true });
  });

  it("removes a connector after saying who loses it", async () => {
    await makeTriage(demoData(now));
    fireEvent.click(button(/^Settings/));
    fireEvent.click(await screen.findByRole("tab", { name: "Semper bots" }));
    const card = await screen.findByRole("group", { name: "Tracker" });
    fireEvent.click(within(card).getByRole("button", { name: "Remove" }));
    expect(within(card).getByText("Remove Tracker? Semper forgets its token. triage can no longer use it.")).toBeTruthy();
    fireEvent.click(within(card).getByRole("button", { name: "Remove it" }));
    await waitFor(() => expect(screen.queryByRole("group", { name: "Tracker" })).toBeNull());
    expect(await screen.findByText("Uses: Nothing yet")).toBeTruthy();
  });
});
