import { afterEach, describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { GetProviderStatusResponseSchema, type ProviderStatus } from "../gen/semper/v1/semper_pb";
import { EARLY_KEY } from "../lib/connections";
import type { SemperData } from "../lib/data";
import { ProviderHealth, provider, snapshot, today } from "../test/build";

// More platforms (DECISIONS 280, 405): Grok Bot, Hermes Agent and the person's
// own bots come first wherever platforms are listed, then the ones that come
// soon, Claude Duet, OpenAI dots and Meta Muse; the rest fold under one closed
// fold at the end, unless one is in use or needs you.

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

const FIRST = ["Grok Bot", "Hermes Agent", "Your own bots", "Claude Duet", "OpenAI dots", "Meta Muse"];

afterEach(() => window.localStorage.clear());

function renderAt(path: string, data: SemperData) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return render(<App data={data} since={since} now={now} history={history} demo />);
}

/** The demo, with exactly these providers running. */
function running(...providers: ProviderStatus[]): SemperData {
  const demo = demoData(now);
  return {
    ...demo,
    getProviderStatus: async () => create(GetProviderStatusResponseSchema, { providers }),
  };
}

const hermes = provider(ProviderHealth.OK, now, { credentialSource: "mock" });

/** The platform rows a list shows now: a folded row is not shown, so it is not here. */
function shownRows(list: HTMLElement): string[] {
  return within(list)
    .getAllByRole("listitem")
    .filter((li) => li.classList.contains("conn"))
    .map((li) => li.getAttribute("aria-label") ?? "");
}

async function connections(data: SemperData) {
  renderAt("/settings", data);
  const dialog = await screen.findByRole("dialog", { name: "Settings" });
  await within(dialog).findByRole("listitem", { name: "Grok Bot" });
  return within(dialog).getAllByRole("list").find((l) => l.classList.contains("conn-list"))!;
}

describe("Settings, Connections: More platforms", () => {
  it("shows the first ones first, then folds the rest under a closed fold with its count", async () => {
    const list = await connections(running(hermes));
    await waitFor(() => expect(shownRows(list)).toEqual(FIRST));
    const toggle = within(list).getByRole("button", { name: "More platforms (9)" });
    // A real button, so the keyboard reaches it; closed to start with.
    expect(toggle.tagName).toBe("BUTTON");
    expect(toggle.getAttribute("type")).toBe("button");
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    toggle.focus();
    expect(document.activeElement).toBe(toggle);
    expect(within(list).queryByRole("listitem", { name: "Claude Managed Agents" })).toBeNull();

    fireEvent.click(toggle);
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    expect(shownRows(list)).toEqual([
      ...FIRST,
      "Rakazo",
      "Claude Managed Agents",
      "Claude Code routines",
      "Claude Desktop local tasks",
      "Claude Cowork scheduled tasks",
      "Claude chat scheduled tasks",
      "Claude in Chrome shortcuts",
      "Another MCP agent",
      "OpenClaw",
    ]);
    // Every folded row is the same row as any other.
    for (const name of ["Claude Managed Agents", "Another MCP agent", "OpenClaw"]) {
      const row = within(list).getByRole("listitem", { name });
      expect(row.querySelector(".logo")).toBeTruthy();
      expect(row.querySelector(".light-slot")).toBeTruthy();
    }
    fireEvent.click(toggle);
    expect(within(list).queryByRole("listitem", { name: "Claude Managed Agents" })).toBeNull();
  });

  it("shows a connected platform from the fold in the main list, in its usual place after the first ones", async () => {
    const claude = provider(ProviderHealth.OK, now, { provider: "claude", credentialSource: "keychain" });
    const desktop = provider(ProviderHealth.OK, now, { provider: "claude-desktop", credentialSource: "local-files" });
    const list = await connections(running(hermes, desktop, claude));
    await waitFor(() => expect(shownRows(list)).toEqual([...FIRST, "Claude Managed Agents", "Claude Desktop local tasks"]));
    expect(within(list).getByRole("button", { name: "More platforms (7)" }).getAttribute("aria-expanded")).toBe("false");
  });

  it("shows a platform from the fold that needs you, with its light", async () => {
    const off = provider(ProviderHealth.STOPPED, now, { provider: "mcp-agent", credentialSource: "", reason: "remote" });
    const list = await connections(running(hermes, off));
    await waitFor(() => expect(shownRows(list)).toEqual([...FIRST, "Another MCP agent"]));
    const row = within(list).getByRole("listitem", { name: "Another MCP agent" });
    expect(within(row).getByText("Switched off")).toBeTruthy();
    expect(within(list).getByRole("button", { name: "More platforms (8)" })).toBeTruthy();
  });

  it("keeps a folded platform's setup open when turning it on moves it out of the fold", async () => {
    const list = await connections(running(hermes));
    fireEvent.click(await within(list).findByRole("button", { name: "More platforms (9)" }));
    const row = within(list).getByRole("listitem", { name: "Another MCP agent" });
    fireEvent.click(await within(row).findByRole("button", { name: "Set up" }));
    const sheet = await within(row).findByRole("region", { name: "Another MCP agent setup" });
    fireEvent.click(within(sheet).getByRole("button", { name: "Turn on Another MCP agent" }));
    // On, waiting for a connection: it needs you, so it leaves the fold, with its sheet still open.
    await waitFor(() => expect(shownRows(list).slice(0, 7)).toEqual([...FIRST, "Another MCP agent"]));
    expect(within(list).getByRole("button", { name: "More platforms (8)" })).toBeTruthy();
    expect(within(list).getByRole("region", { name: "Another MCP agent setup" })).toBe(sheet);
  });
});

describe("Settings, Connections: what is offered (DECISIONS 405)", () => {
  const off = () => running(hermes);
  const SOON = ["Claude Duet", "OpenAI dots", "Meta Muse"];

  it("offers Grok Bot and Hermes Agent, and says Soon for the next ones, with nothing to click", async () => {
    const list = await connections({ ...off(), getConnectorSetup: demoData(now, { notConnected: ["claude-duet", "openai-dots", "meta-muse"] }).getConnectorSetup });
    expect(within(within(list).getByRole("listitem", { name: "Grok Bot" })).getAllByRole("button").length).toBeGreaterThan(0);
    for (const name of SOON) {
      const row = within(list).getByRole("listitem", { name });
      expect(await within(row).findByText("Soon"), name).toBeTruthy();
      expect(within(row).queryAllByRole("button"), name).toHaveLength(0);
    }
    fireEvent.click(within(list).getByRole("button", { name: /^More platforms/ }));
    for (const name of ["Rakazo", "Claude Managed Agents", "Claude Code routines", "Claude Desktop local tasks", "OpenClaw"]) {
      const row = within(list).getByRole("listitem", { name });
      expect(within(row).getByText("Coming later"), name).toBeTruthy();
      expect((within(row).getByRole("button", { name: "Connect" }) as HTMLButtonElement).disabled, name).toBe(true);
    }
  });

  it("keeps the whole row of one that is on already", async () => {
    const demo = demoData(now, { notConnected: ["claude-duet"] });
    await demo.turnOnConnector({ provider: "claude-duet" });
    const list = await connections(demo);
    const row = within(list).getByRole("listitem", { name: "Claude Duet" });
    expect((await within(row).findAllByRole("button")).length).toBeGreaterThan(0);
    expect(within(row).queryByText("Soon")).toBeNull();
  });

  it("offers all of them in a browser that says so, for whoever tests one", async () => {
    window.localStorage.setItem(EARLY_KEY, "on");
    const list = await connections(off());
    for (const name of SOON) {
      const row = within(list).getByRole("listitem", { name });
      expect((await within(row).findAllByRole("button")).length, name).toBeGreaterThan(0);
      expect(within(row).queryByText("Soon"), name).toBeNull();
    }
  });
});

describe("First run: More platforms", () => {
  it("offers the first ones first, and any other MCP agent under the fold", async () => {
    const demo = demoData(now);
    renderAt("/", {
      ...demo,
      getSnapshot: async () => snapshot({ bots: [], providers: [], now }),
      getProviderStatus: async () => create(GetProviderStatusResponseSchema, { providers: [] }),
    });
    const section = await screen.findByRole("region", { name: "Nothing is connected yet" });
    const list = within(section).getByRole("list");
    expect(shownRows(list)).toEqual(FIRST);
    const toggle = within(section).getByRole("button", { name: "More platforms (1)" });
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    fireEvent.click(toggle);
    expect(shownRows(list)).toEqual([...FIRST, "Another MCP agent"]);
    // Not what comes later.
    expect(within(section).queryByText("Rakazo")).toBeNull();
    expect(within(section).queryByText("OpenClaw")).toBeNull();
  });
});

async function rules(data: SemperData) {
  renderAt("/settings", data);
  const dialog = await screen.findByRole("dialog", { name: "Settings" });
  fireEvent.click(within(dialog).getByRole("tab", { name: "Rules" }));
  await within(dialog).findByRole("region", { name: "Grok Bot" });
  return dialog;
}

const regions = (dialog: HTMLElement) =>
  within(dialog)
    .getAllByRole("region")
    .filter((r) => r.classList.contains("rules-platform"))
    .map((r) => r.getAttribute("aria-label"));

describe("Settings, Rules: More platforms", () => {
  it("shows the first ones first and folds Claude Managed Agents while it is not connected", async () => {
    const dialog = await rules(demoData(now, { notConnected: ["claude", "rakazo"] }));
    expect(regions(dialog)).toEqual(FIRST);
    const toggle = within(dialog).getByRole("button", { name: "More platforms (2)" });
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    fireEvent.click(toggle);
    expect(regions(dialog)).toEqual([...FIRST, "Rakazo", "Claude Managed Agents"]);
  });

  it("shows Claude Managed Agents after the first ones while it is connected", async () => {
    const dialog = await rules(demoData(now));
    expect(regions(dialog)).toEqual([...FIRST, "Claude Managed Agents"]);
    expect(within(dialog).getByRole("button", { name: "More platforms (1)" })).toBeTruthy();
  });
});

async function usage(data: SemperData) {
  renderAt("/settings", data);
  const dialog = await screen.findByRole("dialog", { name: "Settings" });
  fireEvent.click(within(dialog).getByRole("tab", { name: "Usage" }));
  const heading = await within(dialog).findByRole("heading", { name: "Agent platforms" });
  return heading.closest("section")!;
}

const blocks = (section: HTMLElement) =>
  within(section)
    .getAllByRole("listitem")
    .filter((li) => li.classList.contains("usage-tool"))
    .map((li) => li.getAttribute("aria-label"));

describe("Settings, Usage: More platforms", () => {
  it("lists the first ones first and folds the other platforms while not in use", async () => {
    const section = await usage(demoData(now, { notConnected: ["claude"] }));
    expect(blocks(section)).toEqual(["Grok Bot, official mode", "Hermes Agent", "Claude Duet", "OpenAI dots", "Meta Muse"]);
    const toggle = within(section).getByRole("button", { name: "More platforms (5)" });
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    fireEvent.click(toggle);
    expect(blocks(section)).toEqual([
      "Grok Bot, official mode",
      "Hermes Agent",
      "Claude Duet",
      "OpenAI dots",
      "Meta Muse",
      "Rakazo",
      "Claude Managed Agents",
      "Claude Code routines",
      "Claude Desktop local tasks",
      "Another MCP agent",
    ]);
  });

  it("shows a platform in use after the first ones", async () => {
    const section = await usage(demoData(now, { everyAsk: true }));
    await waitFor(() =>
      expect(blocks(section)).toEqual(["Grok Bot, official mode", "Hermes Agent", "Claude Duet", "OpenAI dots", "Meta Muse", "Claude Managed Agents", "Claude Desktop local tasks"]),
    );
    expect(within(section).getByRole("button", { name: "More platforms (3)" })).toBeTruthy();
  });

  it("leaves Semper's own requests as they are", async () => {
    const section = await usage(demoData(now));
    const own = within(section.parentElement!).getByRole("heading", { name: "Semper's own requests" }).closest("section")!;
    expect(within(own).queryByRole("button", { name: /^More platforms/ })).toBeNull();
    expect(within(own).getByRole("listitem", { name: "GitHub release check" })).toBeTruthy();
  });
});
