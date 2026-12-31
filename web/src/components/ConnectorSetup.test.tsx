import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import {
  AskAction,
  AskSchema,
  BotSchema,
  ConnectorAgentSchema,
  ConnectorConnectionSchema,
  ConnectorLogEntrySchema,
  ConnectorReachSchema,
  ConnectorRelaySchema,
  ConnectorSetupSchema,
  ConnectorStopSchema,
  ConnectorTunnelSchema,
  GetCloudflaredResponseSchema,
  GetConnectorSetupResponseSchema,
  GetSnapshotResponseSchema,
  InterruptKind,
  InterruptSchema,
  InterruptState,
  ListConnectionRequestsResponseSchema,
  ProviderStatusSchema,
  WatchConnectionRequestsResponseSchema,
} from "../gen/semper/v1/semper_pb";
import { STUCK_MS, connectorMessage } from "../lib/connector";
import { EARLY_KEY } from "../lib/connections";
import type { SemperData } from "../lib/data";
import { BotHealth, ProviderHealth, snapshot, today, yesterday } from "../test/build";

// The Semper connector in Settings (DECISIONS 198 to 203): a row for each
// platform, the same as every other provider, and a setup sheet with the
// numbered steps. The demo's daemon answers like the real one, with a made-up
// Funnel and door; nothing leaves the computer.

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

/** Their setup is built and tested, and the app does not offer it yet (DECISIONS 405). */
beforeEach(() => window.localStorage.setItem(EARLY_KEY, "on"));
afterEach(() => window.localStorage.clear());

/** The demo before Claude Duet is set up. */
function fresh(): SemperData {
  return demoData(now, { notConnected: ["claude-duet"] });
}

function renderAt(path: string, data: SemperData = fresh()) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return render(<App data={data} since={since} now={now} history={history} demo />);
}

const PATHS: Record<string, string> = { "Claude Duet": "claude-duet", "OpenAI dots": "openai-dots", "Meta Muse": "meta-muse", Rakazo: "rakazo", "Another MCP agent": "mcp-agent" };

/** The open sheet of a platform that is on, whose way stops where the daemon says, or nowhere: then an agent reports. */
async function sheetAt(name: string, stop: { at: string; words: string } | undefined, onRead?: (checkDoor: boolean) => void) {
  const demo = demoData(now);
  const planner = create(BotSchema, { botKey: `${PATHS[name]}:planner`, provider: PATHS[name], providerBotId: "planner", name: "planner", title: "planner", receiptCompliance: -1, route: "pickup" });
  const connected = !stop || stop.at === "checkin" || stop.at === "refused";
  await demo.turnOnConnector({ provider: PATHS[name] });
  const data: SemperData = {
    ...demo,
    getSnapshot: async () => {
      const s = await demo.getSnapshot({});
      return stop ? s : create(GetSnapshotResponseSchema, { ...s, bots: [...s.bots, planner] });
    },
    getConnectorSetup: async (req) => {
      const res = await demo.getConnectorSetup(req);
      if (req.provider === PATHS[name]) onRead?.(req.checkDoor ?? false);
      return create(GetConnectorSetupResponseSchema, {
        setup: create(ConnectorSetupSchema, {
          ...res.setup!,
          ...(req.provider !== PATHS[name] ? {} : {
            stop: stop && create(ConnectorStopSchema, stop),
            connections: connected ? [create(ConnectorConnectionSchema, { id: "g1", clientName: "A client", redirectHost: "agent.example" })] : [],
            agents: stop ? [] : [create(ConnectorAgentSchema, { key: "planner", botKey: planner.botKey })],
          }),
        }),
      });
    },
  };
  renderAt("/settings", data);
  const row = await screen.findByRole("listitem", { name });
  fireEvent.click(await within(row).findByRole("button", { name: /^(Set up|Open the setup)$/ }));
  const sheet = await within(row).findByRole("region", { name: `${name} setup` });
  return { sheet, steps: within(sheet).getAllByRole("listitem").filter((li) => li.classList.contains("official-step")) };
}

describe("Settings, Connections: the connector's platforms", () => {
  it("lists Claude Duet, OpenAI dots and another MCP agent as rows like any other, off until set up", async () => {
    renderAt("/settings");
    // Another MCP agent folds under More platforms while it is off (DECISIONS 280).
    fireEvent.click(await screen.findByRole("button", { name: /^More platforms/ }));
    for (const name of ["Claude Duet", "OpenAI dots", "Meta Muse", "Rakazo", "Another MCP agent"]) {
      const row = await screen.findByRole("listitem", { name });
      expect(row.classList.contains("conn")).toBe(true);
      expect(row.querySelector(".logo")).toBeTruthy();
      expect(await within(row).findByText("Off")).toBeTruthy();
      expect((within(row).getByRole("button", { name: "Set up" }) as HTMLButtonElement).disabled).toBe(false);
    }
  });

  it("walks three steps, one open at a time: the address, adding it, and the first words (DECISIONS 388)", async () => {
    renderAt("/settings");
    const row = await screen.findByRole("listitem", { name: "Claude Duet" });
    fireEvent.click(await within(row).findByRole("button", { name: "Set up" }));
    const sheet = await within(row).findByRole("region", { name: "Claude Duet setup" });
    const steps = within(sheet).getAllByRole("listitem").filter((li) => li.classList.contains("official-step"));
    expect(steps.map((s) => s.getAttribute("aria-label"))).toEqual(["Your address", "Add Semper in Claude, then allow it here", "Say hello to your agent"]);
    const at = () => steps.map((s) => s.dataset.step);
    expect(at()).toEqual(["now", "next", "next"]);
    // Off: what turning it on does, the button, and nothing of the steps to come.
    const [address, add, hello] = steps as [HTMLElement, HTMLElement, HTMLElement];
    expect(within(address).getByText("The Semper relay passes the encrypted bytes on and does not read them. Nothing works while this computer sleeps.")).toBeTruthy();
    expect((within(address).getByText("tailscale funnel --bg 7725").closest("details") as HTMLDetailsElement).open).toBe(false);
    expect(within(add).queryByRole("link")).toBeNull();
    expect(within(hello).queryByText("Waiting for the first check-in...")).toBeNull();

    fireEvent.click(within(address).getByRole("button", { name: "Turn on Claude Duet" }));
    await waitFor(() => expect(at()).toEqual(["done", "now", "next"]));
    // Done is a lit light and its result. Its details are a click away.
    const ready = within(address).getByText(`Your address is ready: demodemodemodemodemo.relay.example`);
    expect(ready.closest("p")?.querySelector("[data-state]")?.getAttribute("data-state")).toBe("ran");
    expect(within(address).queryByRole("button", { name: "Check the door" })).toBeNull();
    fireEvent.click(within(address).getByRole("button", { name: "Show: Your address" }));
    expect(within(address).getByText("https://demodemodemodemodemo.relay.example/mcp/duet").closest(".official-copy")).toBeTruthy();
    fireEvent.click(within(address).getByRole("button", { name: "Check the door" }));
    expect(await within(address).findByText(/The demo's door answers/)).toBeTruthy();

    // Nothing connects until a platform asks and the person allows it here (DECISIONS 283).
    expect(within(add).getByRole("link", { name: "Add Semper to Claude" })).toBeTruthy();
    expect(within(add).getByText(/its page shows a word and waits/)).toBeTruthy();
    const waits = within(add).getByText("Claude has not asked to connect yet. Add Semper there, then click Connect.");
    expect(waits.closest("p")?.querySelector("[data-state]")?.getAttribute("data-state")).toBe("needs");
    expect(within(sheet).queryByRole("list", { name: "Connections" })).toBeNull();

    // Off again, after a confirm that says what it revokes.
    fireEvent.click(within(sheet).getByRole("button", { name: "Turn off Claude Duet" }));
    expect(within(sheet).getByText(/every connection is revoked/)).toBeTruthy();
    fireEvent.click(within(sheet).getByRole("button", { name: "Turn it off" }));
    await waitFor(() => expect(within(sheet).getByRole("button", { name: "Turn on Claude Duet" })).toBeTruthy());
  });

  // The words to send are the same for every platform, and the agent names
  // itself (DECISIONS 284). The text to paste stays for a platform that does
  // not pass the connector's instructions on, and for a deadline's id.
  for (const name of ["Claude Duet", "OpenAI dots", "Meta Muse", "Rakazo", "Another MCP agent"]) {
    it(`gives the first words for ${name}, waits for them, and keeps the text to paste under a quiet disclosure`, async () => {
      const { sheet, steps } = await sheetAt(name, { at: "checkin", words: "Connected, and no agent has checked in yet." });
      const hello = steps[2]!;
      expect(steps.map((s) => s.dataset.step)).toEqual(["done", "done", "now"]);
      expect(within(hello).getByText("Check in with Semper, report what you are working on, and ask me one question there.")).toBeTruthy();
      expect(within(hello).getByText(/^Each agent picks a short name for itself/)).toBeTruthy();
      const wait = within(hello).getByText("Waiting for the first check-in...");
      expect(wait.closest("p")?.querySelector("[data-state]")?.getAttribute("data-state")).toBe("working");
      expect(hello.textContent).not.toMatch(/Semper id|Paste this once/);
      expect(within(sheet).getByRole("list", { name: "Connections" })).toBeTruthy();

      const more = within(hello).getByText("If your agent does not check in");
      expect(more.tagName).toBe("SUMMARY");
      const details = more.parentElement as HTMLDetailsElement;
      expect(details.open).toBe(false);
      // The text names no id: the same text works for every agent.
      expect(details.textContent).toContain("a short name for yourself");
      expect(within(details).getByText(/the same text works for every agent/)).toBeTruthy();
      expect(within(details).getByText(/A deadline that counts reports still needs your words/)).toBeTruthy();
      expect(details.querySelector("pre code")?.textContent).toContain("semper_checkin");
    });
  }

  it("says that an agent's call did not go through, and why, on the failed light", async () => {
    const words = "Connected, but an agent's last call did not go through. Refused semper_checkin: agent must be a short name for yourself.";
    const { steps } = await sheetAt("Claude Duet", { at: "refused", words });
    expect(within(steps[2]!).getByText(words).closest("p")?.querySelector("[data-state]")?.getAttribute("data-state")).toBe("failed");
  });

  it("lights every step once an agent reports, folds them, and opens the agent", async () => {
    const { steps, sheet } = await sheetAt("Claude Duet", undefined);
    expect(steps.map((s) => s.dataset.step)).toEqual(["done", "done", "done"]);
    for (const s of steps) expect(s.querySelector("[data-state]")?.getAttribute("data-state")).toBe("ran");
    expect(within(steps[2]!).getByText(/1 agent reports to Semper/)).toBeTruthy();
    expect(within(steps[2]!).getByRole("link", { name: "Open standup" }).getAttribute("href")).toBe("/agent/claude-duet%3Astandup");
    expect(within(sheet).queryByText("Waiting for the first check-in...")).toBeNull();
    // Turning it off and revoking stay in reach.
    expect(within(sheet).getByRole("button", { name: "Revoke" })).toBeTruthy();
    expect(within(sheet).getByRole("button", { name: "Turn off Claude Duet" })).toBeTruthy();
  });

  it("says where to look after a minute with nothing, and checks its own address once by itself", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const checks: boolean[] = [];
      const { steps } = await sheetAt("Claude Duet", { at: "add", words: "Claude has not asked to connect yet." }, (check) => checks.push(check));
      expect(within(steps[1]!).queryByText(/Nothing after a minute/)).toBeNull();
      expect(checks).not.toContain(true);
      await act(() => vi.advanceTimersByTimeAsync(STUCK_MS + 100));
      expect(within(steps[1]!).getByText(/Nothing after a minute\? Look in Claude's connectors/)).toBeTruthy();
      expect(await within(steps[1]!).findByText(/The demo's door answers/)).toBeTruthy();
      expect(checks.filter(Boolean)).toHaveLength(1);
    } finally {
      vi.useRealTimers();
    }
  });

  it("opens the text to paste after a minute with no check-in, and says why it may wait", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const words = "Connected, and no agent has checked in yet. Ask one to. If it says it did, it may be waiting for you to allow Semper's tools.";
      const { steps } = await sheetAt("Claude Duet", { at: "checkin", words });
      await act(() => vi.advanceTimersByTimeAsync(STUCK_MS + 100));
      expect(within(steps[2]!).getByText(words)).toBeTruthy();
      expect((within(steps[2]!).getByText("If your agent does not check in").parentElement as HTMLDetailsElement).open).toBe(true);
    } finally {
      vi.useRealTimers();
    }
  });

  it("says the relay is not live before anything is turned on, and promises no address (DECISIONS 233, 245)", async () => {
    const NOT_LIVE = "The Semper relay is not live yet, so this computer has no address. Use your own Tailscale Funnel for now.";
    const demo = fresh();
    const data: SemperData = {
      ...demo,
      getConnectorSetup: async (req) => {
        const res = await demo.getConnectorSetup(req);
        return create(GetConnectorSetupResponseSchema, {
          setup: create(ConnectorSetupSchema, {
            ...res.setup!,
            demo: false,
            connectorUrl: "",
            relay: create(ConnectorRelaySchema, { state: "degraded", words: NOT_LIVE }),
            stop: create(ConnectorStopSchema, { at: "off", words: "Claude Duet is off. Turn it on to get its address." }),
          }),
        });
      },
    };
    renderAt("/settings", data);
    const row = await screen.findByRole("listitem", { name: "Claude Duet" });
    fireEvent.click(await within(row).findByRole("button", { name: "Set up" }));
    const sheet = await within(row).findByRole("region", { name: "Claude Duet setup" });
    const address = within(sheet).getAllByRole("listitem").find((li) => li.getAttribute("aria-label") === "Your address")!;
    expect(within(address).getByText(NOT_LIVE).querySelector("[data-state]")?.getAttribute("data-state")).toBe("failed");
    expect(within(address).queryByText(/Semper opens your address/)).toBeNull();
    expect(within(address).queryByText(/gets this computer an address/)).toBeNull();
    expect(within(address).queryByRole("button", { name: "Copy the address" })).toBeNull();
  });

  it("keeps the person's own Funnel under a quiet disclosure, and switches both ways (DECISIONS 228)", async () => {
    renderAt("/settings");
    const row = await screen.findByRole("listitem", { name: "Claude Duet" });
    fireEvent.click(await within(row).findByRole("button", { name: "Set up" }));
    const sheet = await within(row).findByRole("region", { name: "Claude Duet setup" });
    fireEvent.click(within(sheet).getByRole("button", { name: "Turn on Claude Duet" }));
    await within(sheet).findByText("Your address is ready.");
    fireEvent.click(await within(sheet).findByRole("button", { name: "Show: Your address" }));
    const other = within(sheet).getByText("Use your own Tailscale Funnel instead (no Semper relay in the path)");
    expect(other.tagName).toBe("SUMMARY");
    expect((other.parentElement as HTMLDetailsElement).open).toBe(false);
    fireEvent.click(other);
    fireEvent.click(within(sheet).getByRole("button", { name: "Use my own Funnel" }));

    // The Funnel steps, as before, and the way back.
    await waitFor(() =>
      expect(within(sheet).getAllByRole("listitem").filter((li) => li.classList.contains("official-step"))[0]!.getAttribute("aria-label")).toBe(
        "Open the door with your Tailscale Funnel",
      ),
    );
    expect(within(sheet).getByText("tailscale funnel --bg 7725")).toBeTruthy();
    expect(within(sheet).getByText(/Semper runs nothing for you/)).toBeTruthy();
    // Semper cannot turn the Funnel off, so it says when to (DECISIONS 374).
    expect(within(sheet).getByText("tailscale funnel --https=443 off").parentElement!.textContent).toMatch(/turn it off before you quit Semper/);
    fireEvent.click(within(sheet).getByRole("button", { name: "Look at Funnel" }));
    expect(await within(sheet).findByText("Funnel carries Semper's door, as demo-mac.tail0000.ts.net.")).toBeTruthy();
    expect(within(sheet).getByText("https://demo-mac.tail0000.ts.net/mcp/duet")).toBeTruthy(); // in step 2, to paste
    expect(within(sheet).queryByText("Your address is ready.")).toBeNull();

    fireEvent.click(within(sheet).getByRole("button", { name: "Use the Semper relay instead" }));
    expect(await within(sheet).findByText("Your address is ready.")).toBeTruthy();
    expect(within(sheet).getAllByText("https://demodemodemodemodemo.relay.example/mcp/duet").length).toBeGreaterThan(0);
  });

  it("offers your own address for testing under a quiet disclosure, refuses what it cannot use, and goes back (DECISIONS 281)", async () => {
    const data = fresh();
    renderAt("/settings", data);
    const row = await screen.findByRole("listitem", { name: "Claude Duet" });
    fireEvent.click(await within(row).findByRole("button", { name: "Set up" }));
    const sheet = await within(row).findByRole("region", { name: "Claude Duet setup" });
    fireEvent.click(within(sheet).getByRole("button", { name: "Turn on Claude Duet" }));
    await within(sheet).findByText("Your address is ready.");
    fireEvent.click(await within(sheet).findByRole("button", { name: "Show: Your address" }));

    // Closed, next to the person's own Funnel, in the relay's step.
    const summary = within(sheet).getByText("Use another address (for testing)");
    expect(summary.tagName).toBe("SUMMARY");
    const other = summary.parentElement as HTMLDetailsElement;
    expect(other.open).toBe(false);
    expect(other.previousElementSibling?.querySelector("summary")?.textContent).toBe("Use your own Tailscale Funnel instead (no Semper relay in the path)");
    fireEvent.click(summary);
    expect(within(other).getByText(/Point any https tunnel at Semper's door, port 7725/)).toBeTruthy();
    // The command, with the setup's own port, copyable like every command in Settings.
    expect(within(other).getByText("cloudflared tunnel --url http://127.0.0.1:7725").closest(".official-copy")).toBeTruthy();
    expect(within(other).getByText("Whatever runs the tunnel can read what passes through it. Semper runs nothing for you.")).toBeTruthy();

    // An address Semper cannot use: one sentence that says what to paste, and the door stays.
    const field = within(other).getByLabelText("The https address your tunnel shows") as HTMLInputElement;
    fireEvent.change(field, { target: { value: "http://brave-otter.trycloudflare.com/mcp/duet" } });
    fireEvent.click(within(other).getByRole("button", { name: "Use this address" }));
    expect((await within(other).findByRole("alert")).textContent).toBe(
      "Paste only the https address your tunnel shows, such as https://your-name.trycloudflare.com.",
    );
    expect(within(sheet).getByText("Your address is ready.")).toBeTruthy();

    // A good one: the door is your own address, written one way.
    fireEvent.change(field, { target: { value: " https://Brave-Otter.trycloudflare.com/ " } });
    fireEvent.click(within(other).getByRole("button", { name: "Use this address" }));
    await waitFor(() =>
      expect(within(sheet).getAllByRole("listitem").filter((li) => li.classList.contains("official-step"))[0]!.getAttribute("aria-label")).toBe(
        "Open the door with your own address",
      ),
    );
    const steps = within(sheet).getAllByRole("listitem").filter((li) => li.classList.contains("official-step"));
    const own = steps[0]!;
    expect(within(sheet).queryByText("Your address is ready.")).toBeNull();
    expect(within(own).getByText("cloudflared tunnel --url http://127.0.0.1:7725")).toBeTruthy();
    expect(within(own).getByText("Whatever runs the tunnel can read what passes through it. Semper runs nothing for you.")).toBeTruthy();
    expect((within(own).getByLabelText("The https address your tunnel shows") as HTMLInputElement).value).toBe("https://brave-otter.trycloudflare.com");
    expect(within(own).getByText("If the address changes, paste the new one here, then add the connector again with it.")).toBeTruthy();
    expect(within(own).getByText(/turn it off before you quit Semper/)).toBeTruthy();
    // No Funnel here: Look at Funnel is Funnel's.
    expect(within(own).queryByRole("button", { name: "Look at Funnel" })).toBeNull();
    // Step 2 names the connector at the address, with Copy.
    expect(within(steps[1]!).getByText("https://brave-otter.trycloudflare.com/mcp/duet").closest(".official-copy")).toBeTruthy();

    // The same Check the door row as Funnel's.
    fireEvent.click(within(own).getByRole("button", { name: "Check the door" }));
    expect(await within(own).findByText(/The demo's door answers/)).toBeTruthy();

    // A new address later: the connector's address follows.
    const again = within(own).getByLabelText("The https address your tunnel shows") as HTMLInputElement;
    fireEvent.change(again, { target: { value: "https://calm-heron.trycloudflare.com" } });
    fireEvent.click(within(own).getByRole("button", { name: "Use this address" }));
    expect(await within(sheet).findByText("https://calm-heron.trycloudflare.com/mcp/duet")).toBeTruthy();
    // One door for every platform: dots and another MCP agent have their own paths at it.
    expect((await data.getConnectorSetup({ provider: "openai-dots" })).setup?.connectorUrl).toBe("https://calm-heron.trycloudflare.com/mcp/dots");
    expect((await data.getConnectorSetup({ provider: "mcp-agent" })).setup?.connectorUrl).toBe("https://calm-heron.trycloudflare.com/mcp/other");

    // Back to the relay.
    fireEvent.click(within(sheet).getByRole("button", { name: "Use the Semper relay instead" }));
    expect(await within(sheet).findByText("Your address is ready.")).toBeTruthy();
    expect(within(sheet).getAllByText("https://demodemodemodemodemo.relay.example/mcp/duet").length).toBeGreaterThan(0);
  });

  it("says a dot's words wait in Semper and an event wakes it", async () => {
    const { sheet } = await sheetAt("OpenAI dots", { at: "checkin", words: "" });
    expect(within(sheet).getByText(/one signed event wakes the dot/)).toBeTruthy();
    expect(within(sheet).getByText("Its agents report here, and ask you here: a question, or your approval before they act. ChatGPT's own approval cards stay in ChatGPT.")).toBeTruthy();
    expect(sheet.textContent).toContain("answers_waiting");
  });
});

// Semper's own Cloudflare tunnel (DECISIONS 282): the door while the Semper
// relay is not live. The daemon runs cloudflared; the in-page demo runs no
// tunnel, so these tests answer as the daemon does.
describe("Settings, Connections: Semper's own Cloudflare tunnel", () => {
  const HOST = "brave-otter.trycloudflare.com";
  const URL = `https://${HOST}/mcp/duet`;

  function tunnelData(first: { state: string; words?: string; retryAt?: Date; host?: string; changedAt?: Date }) {
    const demo = fresh();
    let tunnel = first;
    const doors: string[] = [];
    let gets = 0;
    const setupOf = async (provider: string) => {
      const res = await demo.getConnectorSetup({ provider });
      const host = tunnel.host ?? HOST;
      const has = tunnel.state === "ready" || tunnel.state === "changed" || tunnel.state === "reconnecting";
      return create(ConnectorSetupSchema, {
        ...res.setup!,
        demo: false,
        on: true,
        publicDoor: "tunnel",
        stop: create(ConnectorStopSchema, tunnel.state === "ready" || tunnel.state === "changed" ? { at: "add", words: tunnel.state === "changed" ? tunnel.words : "Nothing asked yet." } : { at: "address", words: tunnel.words }),
        connectorUrl: has ? `https://${host}${CONNECTOR_PATH[provider] ?? "/mcp"}` : "",
        relay: create(ConnectorRelaySchema, { state: "off" }),
        tunnel: create(ConnectorTunnelSchema, {
          state: tunnel.state,
          words: tunnel.words ?? "",
          host: has ? host : "",
          leads: true,
          retryAt: tunnel.retryAt ? timestampFromDate(tunnel.retryAt) : undefined,
          changedAt: tunnel.changedAt ? timestampFromDate(tunnel.changedAt) : undefined,
        }),
      });
    };
    const data: SemperData = {
      ...demo,
      getConnectorSetup: async (req) => create(GetConnectorSetupResponseSchema, { setup: await setupOf(req.provider ?? "") }),
      getCloudflared: async (req) => {
        gets++;
        tunnel = { state: "downloading", words: "Getting cloudflared from GitHub..." };
        return create(GetCloudflaredResponseSchema, { setup: await setupOf(req.provider ?? "") });
      },
      setConnectorDoor: async (req) => {
        doors.push(req.door ?? "");
        return demo.setConnectorDoor(req);
      },
    };
    return { data, doors: () => doors, gets: () => gets };
  }
  const CONNECTOR_PATH: Record<string, string> = { "claude-duet": "/mcp/duet", "openai-dots": "/mcp/dots", "meta-muse": "/mcp/muse", rakazo: "/mcp/rakazo", "mcp-agent": "/mcp/other" };

  async function openSheet(data: SemperData, name = "Claude Duet") {
    renderAt("/settings", data);
    const row = await screen.findByRole("listitem", { name });
    fireEvent.click(await within(row).findByRole("button", { name: /^(Set up|Open the setup)$/ }));
    const sheet = await within(row).findByRole("region", { name: `${name} setup` });
    const first = within(sheet).getAllByRole("listitem").find((li) => li.classList.contains("official-step"))!;
    const show = within(first).queryByRole("button", { name: "Show: Your address" });
    if (show) fireEvent.click(show); // done: folded to its light
    return { row, sheet, first };
  }

  const lightOf = (el: HTMLElement) => el.querySelector("[data-state]")?.getAttribute("data-state");

  it("gives the address with one light, Copy and Claude's connectors, says what Cloudflare reads, and asks nothing to type", async () => {
    const { sheet, first } = await openSheet(tunnelData({ state: "ready" }).data);
    expect(first.getAttribute("aria-label")).toBe("Your address");
    expect(lightOf(within(first).getByText("Your address is ready."))).toBe("ran");
    expect(within(first).getByText(URL).closest(".official-copy")).toBeTruthy();
    expect(within(first).queryByRole("link")).toBeNull();
    expect(within(first).getByText(/No account\. Cloudflare carries this address and can read what passes through it\.$/)).toBeTruthy();
    expect(within(first).getByRole("button", { name: "Check the door" })).toBeTruthy();
    // Nothing to type: the only field is your own address, under the closed disclosure with the other doors.
    const other = within(first).getByText("Other ways in");
    expect(other.tagName).toBe("SUMMARY");
    const details = other.parentElement as HTMLDetailsElement;
    expect(details.open).toBe(false);
    for (const input of within(first).queryAllByRole("textbox")) expect(details.contains(input)).toBe(true);
    // While the relay is not live it is no door to pick, and it says so.
    expect(within(details).getByText(/The Semper relay is not live yet/)).toBeTruthy();
    expect(within(details).queryByRole("button", { name: "Use the Semper relay instead" })).toBeNull();
    expect(within(details).getByRole("button", { name: "Use my own Funnel" })).toBeTruthy();
    // Step 2 fills Claude's own window in: no address to copy, no page to find (DECISIONS 329).
    const second = within(sheet).getByRole("listitem", { name: "Add Semper in Claude, then allow it here" });
    const add = within(second).getByRole("link", { name: "Add Semper to Claude" });
    const href = new window.URL(add.getAttribute("href")!);
    expect(href.origin + href.pathname).toBe("https://claude.ai/customize/connectors");
    expect(href.searchParams.get("connectorName")).toBe("Semper");
    expect(href.searchParams.get("connectorUrl")).toBe(URL);
    expect(add.getAttribute("rel")).toContain("noreferrer");
    fireEvent.click(within(second).getByText("On a Team or Enterprise plan"));
    const team = within(second).getByRole("link", { name: "Add it for the team" });
    expect(new window.URL(team.getAttribute("href")!).pathname).toBe("/admin-settings/connectors");
    expect(within(second).getByText(/sees the connector and its address, but no one gets in without your Allow/)).toBeTruthy();
    expect(within(second).getByRole("link", { name: "Open Claude's connectors" }).getAttribute("href")).toBe("https://claude.ai/customize/connectors");
  });

  it("counts Cloudflare's wait on the working light, with no address yet", async () => {
    const { sheet, first } = await openSheet(tunnelData({ state: "busy", words: "Cloudflare is busy. Semper tries again in 2 min.", retryAt: new Date(now.getTime() + 90_000) }).data);
    expect(lightOf(within(first).getByText("Cloudflare is busy. Semper tries again in 2 min."))).toBe("working");
    expect(within(first).queryByRole("button", { name: "Copy the address" })).toBeNull();
    // Nothing to fill in yet, so no button that would open Claude with a wrong address.
    expect(within(sheet).queryByRole("link", { name: "Add Semper to Claude" })).toBeNull();
  });

  it("offers Get cloudflared when it is missing, then shows the download working", async () => {
    const t = tunnelData({ state: "missing", words: "Semper needs cloudflared, Cloudflare's free tunnel program, to open your address." });
    const { row, first } = await openSheet(t.data);
    expect(lightOf(within(first).getByText(/Semper needs cloudflared/))).toBe("needs");
    expect(await within(row).findByText("Needs cloudflared")).toBeTruthy();
    fireEvent.click(within(first).getByRole("button", { name: "Get cloudflared" }));
    expect(await within(first).findByText("Getting cloudflared from GitHub...")).toBeTruthy();
    expect(lightOf(within(first).getByText("Getting cloudflared from GitHub..."))).toBe("working");
    expect(t.gets()).toBe(1);
  });

  it("needs you when the address changed: the new address with Copy, and where to give it", async () => {
    const words = "Claude Duet's address changed. Give Claude the new one.";
    const { row, sheet, first } = await openSheet(tunnelData({ state: "changed", words, host: "calm-heron.trycloudflare.com" }).data);
    const second = within(sheet).getByRole("listitem", { name: "Add Semper in Claude, then allow it here" });
    expect(second.dataset.step).toBe("now");
    expect(lightOf(within(second).getByText(words))).toBe("needs");
    expect(within(first).getByText("https://calm-heron.trycloudflare.com/mcp/duet").closest(".official-copy")).toBeTruthy();
    const add = within(sheet).getByRole("link", { name: "Add Semper to Claude" });
    expect(new window.URL(add.getAttribute("href")!).searchParams.get("connectorUrl")).toBe("https://calm-heron.trycloudflare.com/mcp/duet");
    expect(await within(row).findByText("Address changed")).toBeTruthy();
  });

  it("says the tunnel lost its connection, on the failed light, and keeps its address while Semper waits (DECISIONS 285)", async () => {
    const words = "The tunnel lost its connection. Semper waits for it to come back.";
    const { row, first } = await openSheet(tunnelData({ state: "reconnecting", words }).data);
    expect(lightOf(within(first).getByText(words))).toBe("failed");
    expect(within(first).getByText(URL).closest(".official-copy")).toBeTruthy();
    expect(await within(row).findByText("Reconnecting")).toBeTruthy();
  });

  it("says when the address changed, next to the new address (DECISIONS 287)", async () => {
    const words = "Claude Duet's address changed. Give Claude the new one.";
    const { first } = await openSheet(tunnelData({ state: "changed", words, host: "calm-heron.trycloudflare.com", changedAt: today(8, 50) }).data);
    expect(lightOf(within(first).getByText("The address changed at 08:50. Give Claude the new one."))).toBe("needs");
    expect(within(first).queryByText(words)).toBeNull();
    expect(within(first).getByText("https://calm-heron.trycloudflare.com/mcp/duet").closest(".official-copy")).toBeTruthy();
  });

  it("gives dots its own path, ChatGPT's page for it, and what to choose there (DECISIONS 389)", async () => {
    const { sheet } = await openSheet(tunnelData({ state: "ready" }).data, "OpenAI dots");
    const add = within(sheet).getByRole("listitem", { name: "Add Semper in ChatGPT, then allow it here" });
    expect(within(add).getByText(`https://${HOST}/mcp/dots`).closest(".official-copy")).toBeTruthy();
    expect(within(add).getByText(/Add custom MCP server.*pick OAuth.*Create as a plugin/)).toBeTruthy();
    expect(within(add).getByRole("link", { name: "Open ChatGPT's plugins" }).getAttribute("href")).toBe("https://chatgpt.com/plugins");
    expect(within(add).getByRole("link", { name: "Open your own plugins" }).getAttribute("href")).toBe("https://chatgpt.com/plugins?view=personal");
  });

  it("gives another MCP agent the address, and one line for Claude Code and Codex on another computer (DECISIONS 389)", async () => {
    const { sheet } = await openSheet(tunnelData({ state: "ready" }).data, "Another MCP agent");
    const add = within(sheet).getByRole("listitem", { name: "Add Semper in your agent, then allow it here" });
    expect(within(add).getByText(`https://${HOST}/mcp/other`)).toBeTruthy();
    expect(within(add).getByText(`codex mcp add semper --url https://${HOST}/mcp/other`)).toBeTruthy();
    expect(within(add).getByText(/^claude mcp add -s user --transport http semper .* && claude mcp login semper$/)).toBeTruthy();
  });

  // One message connects the bot and goes on to its first check-in (DECISIONS 303, 389).
  for (const [name, provider, path] of [["Meta Muse", "meta-muse", "/mcp/muse"], ["Rakazo", "rakazo", "/mcp/rakazo"]] as const) {
    it(`gives ${name} one message to paste in its chat, with the address in it`, async () => {
      // Copy needs a clipboard, which jsdom has only when a test gives it one.
      const writeText = vi.fn(async (_: string) => {});
      Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
      try {
        const { sheet } = await openSheet(tunnelData({ state: "ready" }).data, name);
        const add = within(sheet).getAllByRole("listitem").find((li) => li.dataset.step === "now")!;
        expect(within(add).getByText(/It connects itself, starts the sign-in, then says hello\. No key to paste\.$/)).toBeTruthy();
        fireEvent.click(within(add).getByRole("button", { name: "Copy the message" }));
        expect(writeText).toHaveBeenCalledWith(connectorMessage(provider, `https://${HOST}${path}`));
      } finally {
        Object.defineProperty(navigator, "clipboard", { value: undefined, configurable: true });
      }
    });
  }

  it("keeps Rakazo's own form under a quiet disclosure (DECISIONS 336)", async () => {
    const { sheet } = await openSheet(tunnelData({ state: "ready" }).data, "Rakazo");
    const form = within(sheet).getByText("Or fill in Rakazo's form yourself").parentElement as HTMLDetailsElement;
    expect(form.open).toBe(false);
    expect(within(form).getByText(/choose Connect apps at the bottom of the sidebar.*Name it Semper and give it this address/)).toBeTruthy();
    expect(within(form).getByText(`https://${HOST}/mcp/rakazo`)).toBeTruthy();
    expect(within(form).getByText(/If you run Rakazo yourself/)).toBeTruthy();
  });

  it("goes back to the tunnel from your own Funnel while the relay is not live", async () => {
    const t = tunnelData({ state: "ready" });
    const { first } = await openSheet(t.data);
    fireEvent.click(within(first).getByText("Other ways in"));
    fireEvent.click(within(first).getByRole("button", { name: "Use my own Funnel" }));
    await waitFor(() => expect(t.doors()).toEqual(["funnel"]));
  });
});

describe("the in-page demo's connector", () => {
  it("runs no tunnel, as the daemon's demo", async () => {
    const demo = fresh();
    await expect(demo.getCloudflared({ provider: "claude-duet" })).rejects.toThrow(/does not run a Cloudflare tunnel/);
    await expect(demo.setConnectorDoor({ provider: "claude-duet", door: "tunnel" })).rejects.toThrow(/cannot run a Cloudflare tunnel/);
  });
});

describe("an ask from a Duet agent that waits in Duet (DECISIONS 202)", () => {
  it("says so and offers Open in Duet", async () => {
    const demo = fresh();
    const planner = create(BotSchema, {
      botKey: "claude-duet:planner",
      provider: "claude-duet",
      providerBotId: "planner",
      name: "planner",
      title: "planner",
      health: BotHealth.NEEDS_YOU,
      receiptCompliance: -1,
      route: "pickup",
    });
    const details = [{ key: "in_app", value: "yes" }];
    const ask = create(InterruptSchema, {
      id: "int-duet",
      kind: InterruptKind.APPROVAL,
      state: InterruptState.OPEN,
      botKey: planner.botKey,
      title: "Approve the calendar change in Duet?",
      createdAt: timestampFromDate(now),
      details,
      ask: create(AskSchema, {
        kind: "choice",
        entryId: "ask_duet_1",
        entryHash: "ask_duet_1-v1",
        prompt: "Approve the calendar change in Duet?",
        options: [{ label: "Done", value: "Done" }],
        allowCustom: true,
        actions: [AskAction.CHOOSE, AskAction.CUSTOM],
        status: "open",
        details,
      }),
    });
    const duet = create(ProviderStatusSchema, { provider: "claude-duet", health: ProviderHealth.OK, credentialSource: "oauth" });
    const data: SemperData = { ...demo, getSnapshot: async () => snapshot({ bots: [planner], interrupts: [ask], providers: [duet], now }) };
    renderAt("/", data);
    const line = await screen.findByText("This waits for you in Claude Duet. Approve it there: Semper cannot.", {});
    const foot = line.closest(".ask-foot") as HTMLElement;
    expect(within(foot).getByRole("link", { name: "Open in Duet" }).getAttribute("href")).toBe("https://claude.ai/duet");
  });

  it("says so for a blocked report that waits in Duet too", async () => {
    const demo = fresh();
    const planner = create(BotSchema, {
      botKey: "claude-duet:planner",
      provider: "claude-duet",
      providerBotId: "planner",
      name: "planner",
      title: "planner",
      health: BotHealth.NEEDS_YOU,
      receiptCompliance: -1,
      route: "pickup",
    });
    const blocked = create(InterruptSchema, {
      id: "int-duet-blocked",
      kind: InterruptKind.QUESTION,
      state: InterruptState.OPEN,
      botKey: planner.botKey,
      title: "Approve the payment in Duet",
      createdAt: timestampFromDate(now),
      details: [
        { key: "summary", value: "Approve the payment in Duet" },
        { key: "in_app", value: "yes" },
      ],
    });
    const duet = create(ProviderStatusSchema, { provider: "claude-duet", health: ProviderHealth.OK, credentialSource: "oauth" });
    const data: SemperData = { ...demo, getSnapshot: async () => snapshot({ bots: [planner], interrupts: [blocked], providers: [duet], now }) };
    renderAt("/", data);
    const line = await screen.findByText("This waits for you in Claude Duet. Approve it there: Semper cannot.", {});
    const foot = line.closest(".ask-foot") as HTMLElement;
    expect(within(foot).getByRole("link", { name: "Open in Duet" }).getAttribute("href")).toBe("https://claude.ai/duet");
  });
});

// The morning after (DECISIONS 299, 301): Claude was given the new address
// and connected again with the person's Allow, while its old connector still
// exists in Claude. The sheet tells the two apart by when each was made,
// says which one is left on the old address and what to do, and keeps Revoke
// the person's click. The log lists what happened; the reach line says only
// what Semper knows.
describe("Settings, Connections: two connections from the same client", () => {
  const madeOld = yesterday(18, 2);
  const usedOld = yesterday(19, 45);
  const madeNew = new Date(now.getTime() - 30 * 60_000);
  const usedNew = new Date(now.getTime() - 50_000);
  const changed = new Date(now.getTime() - 45 * 60_000);

  function twoData() {
    const demo = fresh();
    const revoked: string[] = [];
    const reach = create(ConnectorReachSchema, {
      provider: "claude-duet",
      name: "Claude Duet",
      lastReachedAt: timestampFromDate(usedNew),
      addressChangedAt: timestampFromDate(changed),
    });
    const data: SemperData = {
      ...demo,
      getConnectorSetup: async (req) => {
        const res = await demo.getConnectorSetup({ provider: req.provider });
        return create(GetConnectorSetupResponseSchema, {
          setup: create(ConnectorSetupSchema, {
            ...res.setup!,
            on: true,
            stop: undefined,
            agents: [create(ConnectorAgentSchema, { key: "planner", botKey: "claude-duet:planner" })],
            connections: [
              create(ConnectorConnectionSchema, { id: "g_old", clientName: "Claude", redirectHost: "claude.ai", createdAt: timestampFromDate(madeOld), lastUsedAt: timestampFromDate(usedOld), unusedSinceChange: true }),
              create(ConnectorConnectionSchema, { id: "g_new", clientName: "Claude", redirectHost: "claude.ai", createdAt: timestampFromDate(madeNew), lastUsedAt: timestampFromDate(usedNew) }),
            ],
            log: [
              create(ConnectorLogEntrySchema, { id: 4n, kind: "unused", words: "A connection of Claude's (back to claude.ai) was not used since the address changed, while a newer one is.", at: timestampFromDate(madeNew), lastAt: timestampFromDate(madeNew), count: 1 }),
              create(ConnectorLogEntrySchema, { id: 3n, kind: "connected", words: "Claude connected, back to claude.ai.", at: timestampFromDate(madeNew), lastAt: timestampFromDate(madeNew), count: 1 }),
              create(ConnectorLogEntrySchema, { id: 2n, kind: "address", words: "Semper's address changed from brave-otter.trycloudflare.com to calm-heron.trycloudflare.com.", at: timestampFromDate(changed), lastAt: timestampFromDate(changed), count: 1 }),
              create(ConnectorLogEntrySchema, { id: 1n, kind: "refused", outcome: "unknown_path", words: "Refused a call to a path Semper does not serve.", at: timestampFromDate(usedOld), lastAt: timestampFromDate(changed), count: 3, door: true }),
            ],
          }),
        });
      },
      listConnectionRequests: async () => create(ListConnectionRequestsResponseSchema, { reach: [reach] }),
      async *watchConnectionRequests(_req, opts) {
        yield create(WatchConnectionRequestsResponseSchema, { reach: [reach] });
        await new Promise<void>((resolve) => opts?.signal?.addEventListener("abort", () => resolve()));
      },
      revokeConnectorConnection: async (req) => {
        revoked.push(req.connectionId ?? "");
        return demo.revokeConnectorConnection(req);
      },
    };
    return { data, revoked: () => revoked };
  }

  it("says when each was made, which is left on the old address, and leaves Revoke to the person", async () => {
    const { data, revoked } = twoData();
    renderAt("/settings", data);
    const row = await screen.findByRole("listitem", { name: "Claude Duet" });
    fireEvent.click(await within(row).findByRole("button", { name: /^(Set up|Open the setup)$/ }));
    const sheet = await within(row).findByRole("region", { name: "Claude Duet setup" });
    const list = await within(sheet).findByRole("list", { name: "Connections" });
    const rows = within(list).getAllByRole("listitem");
    expect(rows).toHaveLength(2);
    expect(rows[0]!.textContent).toContain("Connected 18:02 yesterday. Last used 19:45 yesterday.");
    expect(rows[1]!.textContent).toContain("Connected today at");
    expect(rows[1]!.textContent).toContain("Last used 50 s ago.");
    const unused = within(rows[0]!).getByText(
      "Not used since the address changed. Claude's old connector still points at the old address: remove it in Claude, then Revoke it here.",
    );
    expect(unused.closest("p")?.querySelector("[data-state]")?.getAttribute("data-state")).toBe("needs");
    expect(rows[1]!.textContent).not.toContain("Not used since the address changed");
    // Semper never revokes it: only the click does.
    expect(revoked()).toEqual([]);
    fireEvent.click(within(rows[0]!).getByRole("button", { name: "Revoke" }));
    await waitFor(() => expect(revoked()).toEqual(["g_old"]));

    // The reach line: a past call, in the past tense, never "connected".
    const line = await within(sheet).findByText("Claude last reached Semper 50 s ago.");
    expect(line.closest("p")?.querySelector("[data-state]")?.getAttribute("data-state")).toBe("quiet");

    // The log, under a quiet disclosure, newest first, with the door's refusals.
    const log = within(sheet).getByText("Connection log");
    expect(log.tagName).toBe("SUMMARY");
    const items = within(within(sheet).getByRole("list", { name: "Claude Duet connection log" })).getAllByRole("listitem");
    expect(items.map((li) => li.querySelector("[data-state]")?.getAttribute("data-state"))).toEqual(["needs", "ran", "needs", "failed"]);
    expect(items[3]!.textContent).toContain("3 times, last");
  });
});
