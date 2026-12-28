import { afterEach, describe, expect, it } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { ConnectorRelaySchema, GetUsageResponseSchema, UsageCallSchema, UsageToolSchema, type GetUsageResponse } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { TOOL_NAMES } from "../lib/tools";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

function renderAt(data: SemperData, demo = true) {
  const history = createMemoryHistory({ initialEntries: ["/settings"] });
  return render(<App data={data} since={since} now={now} history={history} demo={demo} />);
}

async function openUsage(data: SemperData, demo = true) {
  renderAt(data, demo);
  const dialog = await screen.findByRole("dialog", { name: "Settings" });
  fireEvent.click(within(dialog).getByRole("tab", { name: "Usage" }));
  await within(dialog).findByRole("heading", { name: "Agent platforms" });
  return dialog;
}

/** The demo's answer, changed by f: as the daemon would answer it. */
function withUsage(f: (u: GetUsageResponse) => GetUsageResponse): SemperData {
  const demo = demoData(now);
  return { ...demo, getUsage: async (...a) => f(await demo.getUsage(...a)) };
}

describe("Settings, Usage (DECISIONS 183)", () => {
  afterEach(() => window.localStorage.clear());

  it("comes right after Connections and Semper bots", async () => {
    renderAt(demoData(now));
    const dialog = await screen.findByRole("dialog", { name: "Settings" });
    const tabs = within(dialog).getAllByRole("tab").map((t) => t.textContent);
    expect(tabs.slice(0, 3)).toEqual(["Connections", "Semper bots", "Usage"]);
  });

  it("lists every platform, Semper's own requests, this computer, the services it only names and the code from others", async () => {
    const dialog = await openUsage(demoData(now));
    for (const h of ["Agent platforms", "Semper's own requests", "On this computer", "Services Semper only recognizes", "Code from others"]) {
      expect(within(dialog).getByRole("heading", { name: h })).toBeTruthy();
    }
    // The platforms after the first five fold under More platforms while not in use (DECISIONS 280).
    fireEvent.click(within(dialog).getByRole("button", { name: /^More platforms/ }));
    for (const name of ["Grok Bot, official mode", "Hermes Agent", "Claude Managed Agents", "Claude Code routines", "Claude Desktop local tasks", "GitHub release check"]) {
      expect(within(dialog).getByRole("listitem", { name })).toBeTruthy();
    }
    expect(within(dialog).getByText("Demo: the counts are made up.")).toBeTruthy();
    // Every block is folded to its row, so the page reads as a list.
    expect(within(dialog).getByRole("listitem", { name: "Grok Bot, official mode" }).querySelector("details")?.open).toBe(false);
    // Every service the link table names, and the line that says Semper never calls them.
    expect(within(dialog).getByText("Semper never contacts these. It names their links.")).toBeTruthy();
    for (const name of Object.values(TOOL_NAMES)) expect(within(dialog).getAllByText(name).length).toBeGreaterThan(0);
    expect(within(dialog).getByRole("link", { name: "Open-source licenses" }).getAttribute("href")).toBe("/licenses.txt");
    expect(within(dialog).getByText(/The semper program, Go: \d+ packages\./)).toBeTruthy();
    // The spellchecker is the desktop app's: not in a browser.
    expect(within(dialog).queryByRole("listitem", { name: "Desktop app spellchecker" })).toBeNull();
    expect(within(dialog).getByText("No model is set up for Ask Semper or for bots. Nothing leaves for one.")).toBeTruthy();
  }, 20_000); // the whole page of tables: slow on a busy machine

  it("a platform says how it connects, what it reads with counts, and what it sends", async () => {
    const dialog = await openUsage(demoData(now));
    const hermes = within(within(dialog).getByRole("listitem", { name: "Hermes Agent" }));
    expect(hermes.getAllByText("http://127.0.0.1:8642").length).toBeGreaterThan(0);
    expect(hermes.getAllByText(/calls since Semper started\./).length).toBeGreaterThan(0);
  });

  it("shows a call no declaration names, never hides it", async () => {
    const data = withUsage((u) =>
      create(GetUsageResponseSchema, {
        ...u,
        undescribed: [create(UsageCallSchema, { tool: "hermes", key: "getAgentSecrets", count: 2n, lastAt: timestampFromDate(now) })],
      }),
    );
    const dialog = await openUsage(data);
    expect(within(dialog).getByRole("heading", { name: "Not described yet" })).toBeTruthy();
    expect(within(dialog).getByText("getAgentSecrets")).toBeTruthy();
    expect(within(dialog).getByText("2 calls since Semper started. Last 0 s ago.")).toBeTruthy();
  });

  it("names keychain items and never shows a value", async () => {
    const dialog = await openUsage(demoData(now));
    expect(within(dialog).getByRole("heading", { name: "Keychain items" })).toBeTruthy();
    expect(within(dialog).getByText("semper / claude-api-key")).toBeTruthy();
    expect(dialog.textContent).not.toMatch(/sk-ant-|Bearer [A-Za-z0-9]{16}/);
    expect(within(dialog).getByText("127.0.0.1:7724")).toBeTruthy();
  });

  it("opens from a connected row's What Semper calls, at that tool", async () => {
    renderAt(demoData(now));
    const dialog = await screen.findByRole("dialog", { name: "Settings" });
    const hermes = await within(dialog).findByRole("listitem", { name: "Hermes Agent" });
    // A row that is not connected has no link: there is nothing to call yet.
    expect(within(within(dialog).getByRole("listitem", { name: "Grok Bot" })).queryByRole("button", { name: "What Semper calls" })).toBeNull();
    fireEvent.click(await within(hermes).findByRole("button", { name: "What Semper calls" }));
    const block = await within(dialog).findByRole("listitem", { name: "Hermes Agent" });
    expect(block.querySelector("details")?.open).toBe(true);
    fireEvent.click(within(block).getByRole("button", { name: "Status in Connections" }));
    expect(await within(dialog).findByText("The platforms your agents are on.")).toBeTruthy();
  });

  it("on the demo, the relay row follows the demo's connector: On while a platform is on with the relay as its door (DECISIONS 274)", async () => {
    const demo = demoData(now, { notConnected: ["claude-duet"] });
    const relayRow = async () => {
      const dialog = await openUsage(demo);
      const r = within(dialog).getByRole("listitem", { name: "Semper relay" });
      return r.querySelector(".usage-tool-state")?.textContent;
    };
    expect(await relayRow()).toBe("Off");
    document.body.innerHTML = "";

    await demo.turnOnConnector({ provider: "claude-duet" });
    expect(await relayRow()).toBe("On");
    const u = await demo.getUsage({});
    expect(u.tools.find((t) => t.id === "relay")?.address).toBe("https://demodemodemodemodemo.relay.example");
    document.body.innerHTML = "";

    await demo.setConnectorDoor({ provider: "claude-duet", door: "funnel" });
    expect(await relayRow()).toBe("Off");
    expect((await demo.getUsage({})).tools.find((t) => t.id === "relay")?.whyOff).toBe("Off: the Semper connector uses your own Tailscale Funnel.");
    document.body.innerHTML = "";

    // Your own address (DECISIONS 281): the relay is off, and says whose address carries the door.
    await demo.setConnectorDoor({ provider: "claude-duet", door: "address", address: "https://brave-otter.trycloudflare.com" });
    expect(await relayRow()).toBe("Off");
    expect((await demo.getUsage({})).tools.find((t) => t.id === "relay")?.whyOff).toBe(
      "Off: the Semper connector uses your own address, https://brave-otter.trycloudflare.com.",
    );
  });

  it("draws the Semper relay's own state, and says plainly when it is not live (DECISIONS 233, 245)", async () => {
    const NOT_LIVE = "The Semper relay is not live yet, so this computer has no address. Use your own Tailscale Funnel for now.";
    const relayAs = (relay: { state: string; words?: string; domain?: string; host?: string }, active: boolean, whyOff = "") =>
      withUsage((u) =>
        create(GetUsageResponseSchema, {
          ...u,
          tools: u.tools.map((t) => (t.id === "relay" ? create(UsageToolSchema, { ...t, active, whyOff, relay: create(ConnectorRelaySchema, relay) }) : t)),
        }),
      );
    const row = async (data: SemperData) => {
      const dialog = await openUsage(data, false);
      return within(dialog).getByRole("listitem", { name: "Semper relay" });
    };
    const state = (r: HTMLElement) => ({
      light: r.querySelector(".usage-tool-state [data-state]")?.getAttribute("data-state"),
      words: r.querySelector(".usage-tool-state")?.textContent,
    });

    let r = await row(relayAs({ state: "degraded", words: NOT_LIVE }, false, NOT_LIVE));
    expect(state(r)).toEqual({ light: "failed", words: "Not live yet" });
    expect(within(r).getByText(NOT_LIVE)).toBeTruthy();
    document.body.innerHTML = "";

    r = await row(relayAs({ state: "degraded", words: "The Semper relay does not answer.", domain: "relay.example" }, false, "The Semper relay does not answer."));
    expect(state(r)).toEqual({ light: "failed", words: "No address" });
    document.body.innerHTML = "";

    r = await row(relayAs({ state: "connecting", domain: "relay.example" }, true));
    expect(state(r)).toEqual({ light: "working", words: "Getting its address" });
    document.body.innerHTML = "";

    r = await row(relayAs({ state: "ready", domain: "relay.example", host: "abc.relay.example" }, true));
    expect(state(r)).toEqual({ light: "ran", words: "On" });
    document.body.innerHTML = "";

    r = await row(relayAs({ state: "off", domain: "relay.example" }, false));
    expect(state(r)).toEqual({ light: "quiet", words: "Off" });
  }, 20_000); // the whole page of tables: slow on a busy machine

  it("the mock daemon's demo says its counts are calls to fake servers", async () => {
    const data = withUsage((u) => create(GetUsageResponseSchema, { ...u, demo: true }));
    const dialog = await openUsage(data, false);
    expect(within(dialog).getByText(/Demo: these are calls to Semper's fake servers on this computer\./)).toBeTruthy();
  });
});
