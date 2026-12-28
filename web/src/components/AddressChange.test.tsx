import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import {
  ConnectorAddressChangeSchema,
  DismissAddressChangeResponseSchema,
  ListConnectionRequestsResponseSchema,
  WatchConnectionRequestsResponseSchema,
  type ConnectorAddressChange,
  type DismissAddressChangeRequest,
} from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { ProviderHealth, bot, provider, snapshot, today } from "../test/build";

// A platform's address changed (DECISIONS 287): Semper's tunnel started
// again with a new address while Claude still has the old one, so its agents
// cannot reach Semper. The Inbox shows a needs-you card with the new address
// to copy, where to give it, short steps and Dismiss.

const now = today(21, 24);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);
const URL = "https://calm-heron.trycloudflare.com/mcp/duet";

afterEach(() => {
  window.localStorage.clear();
  vi.restoreAllMocks();
});

function change(o: Partial<Omit<ConnectorAddressChange, "$typeName">> = {}): ConnectorAddressChange {
  return create(ConnectorAddressChangeSchema, {
    id: "addr_duet_1",
    provider: "claude-duet",
    name: "Claude Duet",
    url: URL,
    previous: "brave-otter.trycloudflare.com",
    changedAt: timestampFromDate(today(21, 20)),
    ...o,
  });
}

/** A quiet Semper whose daemon sends these cards, and the person's clicks on Dismiss. */
function withChanges(list: ConnectorAddressChange[]) {
  let current = list;
  const listeners = new Set<() => void>();
  const dismissed: DismissAddressChangeRequest[] = [];
  const demo = demoData(now);
  const data: SemperData = {
    ...demo,
    getSnapshot: async () => snapshot({ bots: [bot("standup")], providers: [provider(ProviderHealth.OK, now)], now }),
    listConnectionRequests: async () => create(ListConnectionRequestsResponseSchema, { requests: [], addressChanges: current }),
    async *watchConnectionRequests(_req, opts) {
      for (;;) {
        yield create(WatchConnectionRequestsResponseSchema, { requests: [], addressChanges: current });
        await new Promise<void>((resolve) => {
          const done = () => {
            listeners.delete(done);
            resolve();
          };
          listeners.add(done);
          opts?.signal?.addEventListener("abort", done);
        });
        if (opts?.signal?.aborted) return;
      }
    },
    dismissAddressChange: async (req) => {
      dismissed.push(req as DismissAddressChangeRequest);
      current = current.filter((a) => a.id !== req.id);
      for (const l of [...listeners]) l();
      return create(DismissAddressChangeResponseSchema, {});
    },
  };
  return { data, dismissed };
}

function renderAt(path: string, data: SemperData) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return render(<App data={data} since={since} now={now} history={history} demo />);
}

async function card(title = "Claude Duet's address changed.") {
  return (await screen.findByText(title)).closest("li")!;
}

describe("A platform's address changed, in the Inbox", () => {
  it("is a needs-you card that says what happened and what to do, counted with what needs you", async () => {
    renderAt("/", withChanges([change()]).data);
    const item = await card();
    expect(item.classList.contains("inbox-card")).toBe(true);
    expect(item.querySelector("[data-state]")?.getAttribute("data-state")).toBe("needs");
    expect(item.textContent).toContain("Claude still uses the old one, so your agents cannot reach Semper. Give Claude the new address.");
    expect(within(item).getByText("changed 4 min ago")).toBeTruthy();
    expect(within(item).getByText(URL)).toBeTruthy();
    const steps = within(item).getAllByRole("listitem").map((li) => li.textContent);
    expect(steps).toEqual([
      "In Claude, remove the old Semper connector. Claude cannot change its address.",
      "Click Add Semper to Claude, then Continue and Add.",
      "Click Connect in Claude.",
      "In Semper, pick the word its page shows, then click Allow.",
    ]);
    // Counted like every needs-you item: the Inbox's state and the tab.
    expect(await screen.findByText("1 needs you")).toBeTruthy();
    await waitFor(() => expect(document.title).toBe("(1) Semper"));
  });

  it("Copy the new address puts the full connector address on the clipboard", async () => {
    const writeText = vi.fn(async () => {});
    Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
    renderAt("/", withChanges([change()]).data);
    const item = await card();
    fireEvent.click(within(item).getByRole("button", { name: "Copy the new address" }));
    await waitFor(() => expect(writeText).toHaveBeenCalledWith(URL));
    expect(await within(item).findByRole("button", { name: "Copied" })).toBeTruthy();
    Object.defineProperty(navigator, "clipboard", { value: undefined, configurable: true });
  });

  it("Open Claude's connectors opens Claude's page outside the app", async () => {
    renderAt("/", withChanges([change()]).data);
    const item = await card();
    const open = within(item).getByRole("link", { name: "Open Claude's connectors" });
    expect(open.getAttribute("href")).toBe("https://claude.ai/customize/connectors");
    expect(open.getAttribute("target")).toBe("_blank");
    expect(open.getAttribute("rel")).toContain("noreferrer");
  });

  it("Add Semper to Claude opens Claude's own window with the new address filled in (DECISIONS 329)", async () => {
    renderAt("/", withChanges([change()]).data);
    const add = within(await card()).getByRole("link", { name: "Add Semper to Claude" });
    expect(new window.URL(add.getAttribute("href")!).searchParams.get("connectorUrl")).toBe(URL);
    expect(add.getAttribute("target")).toBe("_blank");
    expect(add.getAttribute("rel")).toContain("noreferrer");
  });

  it("Dismiss sends the person's click, and the card goes", async () => {
    const { data, dismissed } = withChanges([change()]);
    renderAt("/", data);
    const item = await card();
    fireEvent.click(within(item).getByRole("button", { name: "Dismiss" }));
    await waitFor(() => expect(dismissed).toHaveLength(1));
    expect(dismissed[0]).toMatchObject({ provider: "claude-duet", id: "addr_duet_1" });
    await waitFor(() => expect(screen.queryByText("Claude Duet's address changed.")).toBeNull());
    expect(await screen.findByText("nothing needs you")).toBeTruthy();
  });

  it("links ChatGPT's own page for dots (DECISIONS 389)", async () => {
    renderAt("/", withChanges([change({ id: "addr_dots_1", provider: "openai-dots", name: "OpenAI dots", url: "https://calm-heron.trycloudflare.com/mcp/dots" })]).data);
    const item = await card("OpenAI dots's address changed.");
    expect(item.textContent).toContain("ChatGPT still uses the old one");
    expect(within(item).getByRole("link", { name: "Open ChatGPT's plugins" }).getAttribute("href")).toBe("https://chatgpt.com/plugins");
  });

  it("for a platform with no page Semper could confirm, opens its setup sheet instead", async () => {
    renderAt("/", withChanges([change({ id: "addr_muse_1", provider: "meta-muse", name: "Meta Muse", url: "https://calm-heron.trycloudflare.com/mcp/muse" })]).data);
    const item = await card("Meta Muse's address changed.");
    expect(item.textContent).toContain("Muse still uses the old one");
    expect(within(item).queryByRole("link")).toBeNull();
    fireEvent.click(within(item).getByRole("button", { name: "Open the setup" }));
    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByRole("region", { name: "Meta Muse setup" })).toBeTruthy();
  });

  it("shows one card per platform", async () => {
    renderAt("/", withChanges([change(), change({ id: "addr_dots_1", provider: "openai-dots", name: "OpenAI dots" })]).data);
    await card();
    expect(screen.getAllByText(/'s address changed\.$/)).toHaveLength(2);
    expect(await screen.findByText("2 need you")).toBeTruthy();
  });
});

describe("The demo's card", () => {
  it("shows Claude Duet's made-up change on plain Vite, and Dismiss takes it away", async () => {
    renderAt("/", demoData(now, { addressChange: true }));
    const item = await card();
    expect(item.textContent).toContain("Claude still uses the old one");
    expect(within(item).getByText(/^https:\/\/demodemodemodemodemo\.relay\.example\/mcp\/duet$/)).toBeTruthy();
    fireEvent.click(within(item).getByRole("button", { name: "Dismiss" }));
    await waitFor(() => expect(screen.queryByText("Claude Duet's address changed.")).toBeNull());
  });

  it("is not there unless asked for", async () => {
    renderAt("/", demoData(now));
    expect(await screen.findByText("Needs you")).toBeTruthy();
    expect(screen.queryByText("Claude Duet's address changed.")).toBeNull();
  });
});
