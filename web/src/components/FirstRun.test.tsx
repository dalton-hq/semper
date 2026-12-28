import { describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { ConnectProviderResponseSchema, GetProviderStatusResponseSchema } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { ProviderHealth, bot, provider, snapshot, today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

/** A fresh Semper: nothing connected. A connect makes Hermes connected, with one agent. */
function fresh(extra: Partial<SemperData> = {}): SemperData {
  const state = { connected: false };
  const hermes = () => (state.connected ? [provider(ProviderHealth.OK, now)] : []);
  return {
    ...demoData(now, { notConnected: ["claude-duet", "openai-dots", "meta-muse", "rakazo"] }),
    getSnapshot: async () => snapshot({ bots: state.connected ? [bot("standup")] : [], providers: hermes(), now }),
    getProviderStatus: async () => create(GetProviderStatusResponseSchema, { providers: hermes() }),
    connectProvider: vi.fn().mockImplementation(async () => {
      state.connected = true;
      return create(ConnectProviderResponseSchema, { status: provider(ProviderHealth.UNSPECIFIED, now) });
    }),
    ...extra,
  };
}

function renderAt(path: string, data: SemperData) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return render(<App data={data} since={since} now={now} history={history} />);
}

describe("First run", () => {
  it("offers what Semper connects to, and names what comes soon, when nothing is connected (DECISIONS 405)", async () => {
    renderAt("/", fresh());
    const section = await screen.findByRole("region", { name: "Nothing is connected yet" });
    const list = within(section).getByRole("list");
    // Another MCP agent is under More platforms, closed to start with (DECISIONS 280).
    fireEvent.click(within(section).getByRole("button", { name: "More platforms (1)" }));
    const rows = within(list)
      .getAllByRole("listitem")
      .filter((r) => r.classList.contains("conn"));
    expect(rows.map((r) => r.getAttribute("aria-label"))).toEqual([
      "Grok Bot",
      "Hermes Agent",
      "Your own bots",
      "Claude Duet",
      "OpenAI dots",
      "Meta Muse",
      "Another MCP agent",
    ]);
    // The same row for each: a logo, the name, its state and one button, or Soon.
    for (const r of rows) {
      expect(r.classList.contains("conn")).toBe(true);
      expect(r.querySelector(".logo")).toBeTruthy();
      const soon = ["Claude Duet", "OpenAI dots", "Meta Muse"].includes(r.getAttribute("aria-label") ?? "");
      expect(within(r).queryAllByRole("button")).toHaveLength(soon ? 0 : 1);
      expect(within(r).queryAllByText("Soon")).toHaveLength(soon ? 1 : 0);
    }
    expect(within(rows[0]!).getByRole("button", { name: "Connect" })).toBeTruthy();
    expect(within(rows[1]!).getByRole("button", { name: "Connect" })).toBeTruthy();
    expect(within(section).queryByText("OpenClaw")).toBeNull();
    // Nothing can need you yet, so the Inbox says nothing about it.
    expect(screen.queryByRole("heading", { name: "Needs you" })).toBeNull();
  });

  it("offers someone with none of them a bot of their own, before the long list", async () => {
    renderAt("/", fresh());
    const section = await screen.findByRole("region", { name: "Nothing is connected yet" });
    const make = within(section).getByRole("link", { name: "New bot" });
    expect(make.getAttribute("href")).toBe("/bots/new");
    // Above the platforms: under them it was below the fold of an ordinary window (DECISIONS 362).
    expect(make.compareDocumentPosition(within(section).getByRole("list")) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("connects Hermes from the first run, and the Inbox takes its place", async () => {
    const data = fresh();
    renderAt("/", data);
    const section = await screen.findByRole("region", { name: "Nothing is connected yet" });
    const row = within(section).getByRole("listitem", { name: "Hermes Agent" });
    expect(await within(row).findByText("Not connected")).toBeTruthy();
    fireEvent.click(within(row).getByRole("button", { name: "Connect" }));
    const form = await within(row).findByRole("form", { name: "Connect Hermes Agent" });
    fireEvent.change(within(form).getByLabelText("API key"), { target: { value: "hk-local-key-1" } });
    fireEvent.click(within(form).getByRole("button", { name: "Connect" }));
    await waitFor(() => expect(data.connectProvider).toHaveBeenCalledWith({ provider: "hermes", baseUrl: "http://127.0.0.1:8642", apiKey: "hk-local-key-1" }));
    expect(await screen.findByRole("heading", { name: "Needs you" })).toBeTruthy();
    expect(screen.queryByRole("region", { name: "Nothing is connected yet" })).toBeNull();
  });

  it("opens Grok Bot's guide from the first run", async () => {
    renderAt("/", fresh());
    const section = await screen.findByRole("region", { name: "Nothing is connected yet" });
    const row = within(section).getByRole("listitem", { name: "Grok Bot" });
    fireEvent.click(await within(row).findByRole("button", { name: "Connect" }));
    expect(await within(row).findByRole("region", { name: "Official mode setup" })).toBeTruthy();
  });

  it("is not shown once something is connected", async () => {
    renderAt("/", demoData(now));
    expect(await screen.findByRole("heading", { name: "Needs you" })).toBeTruthy();
    expect(screen.queryByRole("region", { name: "Nothing is connected yet" })).toBeNull();
  });

  it("comes back when the only provider was disconnected, though its history stays listed", async () => {
    const leftover = provider(ProviderHealth.OK, now, { credentialSource: "" });
    renderAt(
      "/",
      fresh({
        getSnapshot: async () => snapshot({ bots: [bot("standup")], providers: [leftover], now }),
        getProviderStatus: async () => create(GetProviderStatusResponseSchema, { providers: [leftover] }),
      }),
    );
    const section = await screen.findByRole("region", { name: "Nothing is connected yet" });
    expect(await within(within(section).getByRole("listitem", { name: "Hermes Agent" })).findByText("Not connected")).toBeTruthy();
    // The sidebar does not show it as connected either.
    expect(screen.getByText("No provider connected.")).toBeTruthy();
    expect(screen.queryByRole("list", { name: "Connections" })).toBeNull();
  });
});
