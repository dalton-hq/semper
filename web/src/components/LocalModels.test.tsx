import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient } from "@tanstack/react-query";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { afterEach, describe, expect, it, vi } from "vitest";
import { AskModelSchema, FindLocalModelsResponseSchema, ListSemperBotsResponseSchema, SetAskModelResponseSchema } from "../gen/semper/v1/semper_pb";
import { SemperProvider, type SemperData } from "../lib/data";
import { demoData } from "../demo/snapshot";
import { AskModelSetup } from "./AskModelSetup";

// A model on this computer is picked from a list, not typed (DECISIONS 363).

const OLLAMA = "http://127.0.0.1:11434/v1";
const ollama = {
  name: "Ollama",
  baseUrl: OLLAMA,
  models: [
    { name: "qwen3.5:9b", sizeBytes: 6594474711n, roomTokens: 4096n },
    { name: "gpt-oss:20b", sizeBytes: 13793441244n },
    { name: "llama3:latest", sizeBytes: 4661224676n, noTools: true },
  ],
};
const studio = { name: "LM Studio", baseUrl: "http://127.0.0.1:1234/v1", models: [{ name: "google/gemma-4-26b-a4b", sizeBytes: 17990911801n }] };

type Servers = MessageInitShape<typeof FindLocalModelsResponseSchema>["servers"];

function show(servers: Servers | (() => Servers), model: MessageInitShape<typeof AskModelSchema> = { available: true }, bots: { name: string }[] = []) {
  const findLocalModels = vi.fn(async () => create(FindLocalModelsResponseSchema, { servers: typeof servers === "function" ? servers() : servers }));
  const setAskModel = vi.fn(async (_req: unknown) => create(SetAskModelResponseSchema, { model: { available: true, where: "local" } }));
  const data = { ...demoData(new Date()), findLocalModels, setAskModel, listSemperBots: async () => create(ListSemperBotsResponseSchema, { bots }) } as unknown as SemperData;
  render(
    <SemperProvider data={data} since={new Date()} queryClient={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <AskModelSetup model={create(AskModelSchema, model)} forBots />
    </SemperProvider>,
  );
  return { findLocalModels, setAskModel };
}

const local = () => screen.getByRole("radio", { name: /A model on this computer/ });
const turnOn = () => screen.getByRole("button", { name: /Turn on|Save/ }) as HTMLButtonElement;
const picker = () => screen.findByRole("combobox", { name: "Model" }) as Promise<HTMLSelectElement>;

afterEach(cleanup);

describe("A model on this computer", () => {
  it("says what is here before you choose, and turns one on with no typing", async () => {
    const { setAskModel } = show([ollama, studio]);
    expect(await screen.findByText("Ollama and LM Studio run here, with 3 models you can use. No key needed.")).toBeTruthy();
    fireEvent.click(local());
    const pick = await picker();
    expect([...pick.options].map((o) => [o.text, o.disabled])).toEqual([
      ["Pick a model", true],
      ["qwen3.5:9b, 6.6 GB", false],
      ["gpt-oss:20b, 13.8 GB", false],
      ["llama3:latest, cannot use tools", true],
      ["google/gemma-4-26b-a4b, 18 GB", false],
    ]);
    expect([...pick.querySelectorAll("optgroup")].map((g) => g.label)).toEqual(["Ollama", "LM Studio"]);
    expect(screen.queryByLabelText("Address")).toBeNull();
    expect(turnOn().disabled).toBe(true);

    fireEvent.change(pick, { target: { value: [...pick.options].find((o) => o.text.startsWith("google"))!.value } });
    expect(screen.getByRole("region", { name: "What leaves this computer" }).textContent).toContain("go to the model server at 127.0.0.1:1234/v1, on this computer.");
    fireEvent.click(turnOn());
    await waitFor(() => expect(setAskModel).toHaveBeenCalledWith({ where: "local", model: "google/gemma-4-26b-a4b", baseUrl: "http://127.0.0.1:1234/v1" }));
  });

  it("picks the only one there is, and says when it has little room", async () => {
    show([{ ...ollama, models: [ollama.models[0]!, ollama.models[2]!] }]);
    expect(await screen.findByText("Ollama runs here, with 1 model you can use. No key needed.")).toBeTruthy();
    fireEvent.click(local());
    const pick = await picker();
    expect(pick.selectedOptions[0]!.text).toBe("qwen3.5:9b, 6.6 GB");
    expect(screen.getByText("Ollama lets it read 4,096 tokens at once, which is little for a bot. Raise the context length in Ollama's settings: 64,000 suits agents.")).toBeTruthy();
    expect(turnOn().disabled).toBe(false);
  });

  it("with nothing running, says what to start and looks again", async () => {
    let servers: Servers = [];
    const { findLocalModels } = show(() => servers);
    await waitFor(() => expect(findLocalModels).toHaveBeenCalledTimes(1));
    fireEvent.click(local());
    expect(await screen.findByText("Ollama and LM Studio do not answer on this computer. Start one of them, then look again.")).toBeTruthy();
    expect((screen.getByLabelText("Address") as HTMLInputElement).value).toBe(OLLAMA);
    servers = [ollama];
    fireEvent.click(screen.getByRole("button", { name: "Look again" }));
    expect((await picker()).options.length).toBe(4);
  });

  it("says so when what is here cannot use tools", async () => {
    show([{ ...ollama, models: [ollama.models[2]!] }]);
    fireEvent.click(local());
    expect(await screen.findByText("Ollama has no model that can use tools, and Semper needs one that can. Get one in Ollama, then look again.")).toBeTruthy();
    expect(turnOn().disabled).toBe(true);
  });

  it("takes another address, by hand", async () => {
    const { setAskModel } = show([ollama]);
    fireEvent.click(local());
    await picker();
    fireEvent.click(screen.getByRole("button", { name: "Use another address" }));
    fireEvent.change(screen.getByLabelText("Address"), { target: { value: "http://127.0.0.1:8080/v1" } });
    fireEvent.change(screen.getByRole("textbox", { name: "Model" }), { target: { value: "mistral-small" } });
    fireEvent.click(turnOn());
    await waitFor(() => expect(setAskModel).toHaveBeenCalledWith({ where: "local", model: "mistral-small", baseUrl: "http://127.0.0.1:8080/v1" }));
    fireEvent.click(screen.getByRole("button", { name: "Pick from the list" }));
    expect(await picker()).toBeTruthy();
  });

  it("starts on the one that is on, and by hand when it is on another server", async () => {
    show([ollama], { available: true, where: "local", model: "gpt-oss:20b", baseUrl: OLLAMA });
    expect((await picker()).selectedOptions[0]!.text).toBe("gpt-oss:20b, 13.8 GB");
    cleanup();
    show([ollama], { available: true, where: "local", model: "mistral-small", baseUrl: "http://127.0.0.1:8080/v1" });
    await screen.findByText(/^Ollama runs here/);
    expect((screen.getByLabelText("Address") as HTMLInputElement).value).toBe("http://127.0.0.1:8080/v1");
    expect(within(document.body).queryByRole("combobox", { name: "Model" })).toBeNull();
  });

  // What a bot wrote about a file is in its chats, and they go on with the model you switch to (DECISIONS 393).
  it("says what goes to Anthropic when you switch your bots to Claude", async () => {
    const goes = /^Your bots' chats go on with Claude/;
    const here = { available: true, where: "local", model: "qwen3.5:9b", baseUrl: OLLAMA };
    show([ollama], here, [{ name: "scribe" }]);
    expect(screen.queryByText(goes)).toBeNull();
    fireEvent.click(screen.getByRole("radio", { name: /Claude, with your Anthropic API key/ }));
    const said = await screen.findByText(goes);
    expect(said.textContent).toBe("Your bots' chats go on with Claude: what was said in them goes to Anthropic, also what a bot wrote about your files. Files you sent to a model here do not.");
    expect(screen.getByRole("region", { name: "What leaves this computer" }).contains(said)).toBe(true);
    cleanup();
    for (const [model, bots] of [[{ available: true, where: "anthropic", model: "claude-sonnet-5-5", keySet: true }, [{ name: "scribe" }]], [here, []]] as const) {
      show([ollama], model, [...bots]); // they are there already, or there are none
      fireEvent.click(screen.getByRole("radio", { name: /Claude, with your Anthropic API key/ }));
      await screen.findByText(/No key needed/);
      expect(screen.queryByText(goes)).toBeNull();
      cleanup();
    }
  });
});
