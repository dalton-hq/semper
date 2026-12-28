import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import {
  AllowConnectionResponseSchema,
  ConnectionRequestSchema,
  DenyConnectionResponseSchema,
  ExpiredConnectionRequestSchema,
  ListConnectionRequestsResponseSchema,
  WatchConnectionRequestsResponseSchema,
  type AllowConnectionRequest,
  type ConnectionRequest,
  type DenyConnectionRequest,
  type ExpiredConnectionRequest,
} from "../gen/semper/v1/semper_pb";
import { EARLY_KEY } from "../lib/connections";
import type { SemperData } from "../lib/data";
import { ProviderHealth, bot, provider, snapshot, today } from "../test/build";

// A platform asking to connect (DECISIONS 283): Semper's page waits with a
// word, and the request shows in the Inbox as a needs-you item and in the
// platform's setup sheet: the person picks that word among others, then
// clicks Allow (DECISIONS 310). Nothing allows it but the
// person's click.

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

/** Their setup is built and tested, and the app does not offer it yet (DECISIONS 405). */
beforeEach(() => window.localStorage.setItem(EARLY_KEY, "on"));
afterEach(() => window.localStorage.clear());

function request(o: Partial<Omit<ConnectionRequest, "$typeName">> = {}): ConnectionRequest {
  return create(ConnectionRequestSchema, {
    id: "creq_1",
    provider: "claude-duet",
    name: "Claude Duet",
    redirectHosts: ["claude.ai"],
    words: ["badger", "cedar", "maple", "otter", "quartz", "violin"],
    createdAt: timestampFromDate(today(9, 3)),
    expiresAt: timestampFromDate(today(9, 13)),
    ...o,
  });
}

/** The demo, with the daemon's waiting requests and the person's clicks. */
function withRequests(list: ConnectionRequest[], o: { quiet?: boolean; refuse?: string; expired?: ExpiredConnectionRequest[] } = {}) {
  let current = list;
  let expired = o.expired ?? [];
  const listeners = new Set<() => void>();
  const allowed: AllowConnectionRequest[] = [];
  const denied: DenyConnectionRequest[] = [];
  const changed = () => {
    for (const l of [...listeners]) l();
  };
  // Claude Duet not set up yet: this is its first connection.
  const demo = demoData(now, { notConnected: ["claude-duet"] });
  const data: SemperData = {
    ...demo,
    // A quiet Semper: one agent, nothing else needs you.
    ...(o.quiet ? { getSnapshot: async () => snapshot({ bots: [bot("standup")], providers: [provider(ProviderHealth.OK, now)], now }) } : {}),
    listConnectionRequests: async () => create(ListConnectionRequestsResponseSchema, { requests: current, expired }),
    async *watchConnectionRequests(_req, opts) {
      for (;;) {
        yield create(WatchConnectionRequestsResponseSchema, { requests: current, expired });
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
    allowConnection: async (req) => {
      if (o.refuse) throw new ConnectError(o.refuse, Code.FailedPrecondition);
      allowed.push(req as AllowConnectionRequest);
      current = current.filter((r) => r.provider !== req.provider);
      changed();
      return create(AllowConnectionResponseSchema, {});
    },
    denyConnection: async (req) => {
      denied.push(req as DenyConnectionRequest);
      expired = expired.filter((r) => r.provider !== req.provider);
      current = current.filter((r) => r.provider !== req.provider);
      changed();
      return create(DenyConnectionResponseSchema, {});
    },
  };
  const change = (next: ConnectionRequest[]) => {
    current = next;
    changed();
  };
  return { data, allowed, denied, change };
}

function renderAt(path: string, data: SemperData) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return render(<App data={data} since={since} now={now} history={history} demo />);
}

/** A request that ran out at 08:58, six minutes before now (DECISIONS 330). */
function ranOut(o: Partial<Omit<ExpiredConnectionRequest, "$typeName">> = {}): ExpiredConnectionRequest {
  return create(ExpiredConnectionRequestSchema, { id: "creq_0", provider: "claude-duet", name: "Claude Duet", expiredAt: timestampFromDate(today(8, 58)), ...o });
}

describe("A request to connect that ran out (DECISIONS 330)", () => {
  it("leaves a quiet line in the Inbox that says so and what to do, never counted, until you dismiss it", async () => {
    const { data, denied, allowed } = withRequests([], { quiet: true, expired: [ranOut()] });
    renderAt("/", data);
    const item = (await screen.findByText("A request to connect Claude Duet ran out.")).closest("li")!;
    expect(item.querySelector("[data-state]")?.getAttribute("data-state")).toBe("quiet");
    expect(item.textContent).toContain("Nobody allowed it within 10 minutes, so it ended at 08:58. In Claude, click Connect on Semper again. If you did not ask for it, dismiss this.");
    expect(within(item).queryByRole("button", { name: "Allow" })).toBeNull();
    const open = within(item).getByRole("link", { name: "Open Claude's connectors" });
    expect(open.getAttribute("href")).toBe("https://claude.ai/customize/connectors");
    expect(await screen.findByText("nothing needs you")).toBeTruthy();
    expect(document.title).toBe("Semper");
    fireEvent.click(within(item).getByRole("button", { name: "Dismiss" }));
    await waitFor(() => expect(denied).toHaveLength(1));
    expect(denied[0]).toMatchObject({ provider: "claude-duet" });
    await waitFor(() => expect(screen.queryByText("A request to connect Claude Duet ran out.")).toBeNull());
    expect(allowed).toHaveLength(0);
  });

  it("opens the setup of a platform with no page Semper knows", async () => {
    renderAt("/", withRequests([], { quiet: true, expired: [ranOut({ provider: "meta-muse", name: "Meta Muse" })] }).data);
    const item = (await screen.findByText("A request to connect Meta Muse ran out.")).closest("li")!;
    expect(item.textContent).toContain("Add Semper in Muse again.");
    expect(within(item).getByRole("button", { name: "Open the setup" })).toBeTruthy();
  });

  it("says it in the setup sheet's step, in place of nothing at all", async () => {
    const { data } = withRequests([], { quiet: true, expired: [ranOut()] });
    await data.turnOnConnector({ provider: "claude-duet" });
    renderAt("/settings", data);
    const row = await screen.findByRole("listitem", { name: "Claude Duet" });
    fireEvent.click(await within(row).findByRole("button", { name: /^(Set up|Open the setup)$/ }));
    expect(await within(row).findByText("The last request ran out at 08:58. In Claude, click Connect on Semper again.")).toBeTruthy();
  });
});

describe("An app that called a platform that is off (DECISIONS 358)", () => {
  const off = ranOut({ id: "off_mcp-agent_1", provider: "mcp-agent", name: "Another MCP agent", platformOff: true });

  it("says so in the Inbox, quietly, with the way to turn it on", async () => {
    const { data, denied } = withRequests([], { quiet: true, expired: [off] });
    renderAt("/", data);
    const item = (await screen.findByText("An app tried to connect as Another MCP agent, which is off.")).closest("li")!;
    expect(item.querySelector("[data-state]")?.getAttribute("data-state")).toBe("quiet");
    expect(item.textContent).toContain("Semper refused it at 08:58. If it was yours, turn Another MCP agent on in its setup, then connect again. If not, dismiss this.");
    expect(document.title).toBe("Semper");
    fireEvent.click(within(item).getByRole("button", { name: "Dismiss" }));
    await waitFor(() => expect(denied[0]).toMatchObject({ provider: "mcp-agent" }));
  });

  it("opens that platform's setup, folded or not, which says it beside Turn on", async () => {
    renderAt("/", withRequests([], { quiet: true, expired: [off] }).data);
    const item = (await screen.findByText("An app tried to connect as Another MCP agent, which is off.")).closest("li")!;
    fireEvent.click(within(item).getByRole("button", { name: "Open the setup" }));
    const sheet = await screen.findByRole("region", { name: "Another MCP agent setup" });
    expect(within(sheet).getByRole("button", { name: "Turn on Another MCP agent" })).toBeTruthy();
    expect(within(sheet).getByText("An app tried to connect at 08:58, while this was off. Turn it on, then connect again there.")).toBeTruthy();
  });
});

describe("A request to connect, in the Inbox", () => {
  it("shows as a needs-you item with words to pick from, counted with what needs you, and Allow sends the picked word", async () => {
    const { data, allowed } = withRequests([request()], { quiet: true });
    renderAt("/", data);
    const item = (await screen.findByText("Claude Duet wants to connect.")).closest("li")!;
    expect(item.classList.contains("inbox-card")).toBe(true);
    expect(item.querySelector("[data-state]")?.getAttribute("data-state")).toBe("needs");
    expect(item.textContent).toContain("If you just added Semper in Claude, its page shows a word. Pick that word.");
    expect(within(item).getAllByRole("radio").map((r) => (r as HTMLInputElement).value)).toEqual(["badger", "cedar", "maple", "otter", "quartz", "violin"]);
    expect(within(item).getByText("Back to claude.ai. If the word is not here, or you did not add Semper, click Deny.")).toBeTruthy();
    expect(within(item).getByText("expires in 9 min")).toBeTruthy();
    // Counted like every needs-you item: the Inbox's state, the sidebar and the tab.
    expect(await screen.findByText("1 needs you")).toBeTruthy();
    await waitFor(() => expect(document.title).toBe("(1) Semper"));

    // Nothing is picked for the person, and Allow waits for their pick.
    const allow = within(item).getByRole("button", { name: "Allow" }) as HTMLButtonElement;
    expect(within(item).queryByRole("radio", { checked: true })).toBeNull();
    expect(allow.disabled).toBe(true);
    fireEvent.click(within(item).getByRole("radio", { name: "otter" }));
    expect(allowed).toHaveLength(0);
    fireEvent.click(allow);
    await waitFor(() => expect(allowed).toHaveLength(1));
    expect(allowed[0]).toMatchObject({ provider: "claude-duet", match: "otter" });
    await waitFor(() => expect(screen.queryByText("Claude Duet wants to connect.")).toBeNull());
    expect(await screen.findByText("nothing needs you")).toBeTruthy();
  });

  it("Deny sends the person's click, and nothing is allowed", async () => {
    const { data, allowed, denied } = withRequests([request({ provider: "openai-dots", name: "OpenAI dots", redirectHosts: ["chatgpt.com"] })], {
      quiet: true,
    });
    renderAt("/", data);
    const item = (await screen.findByText("OpenAI dots wants to connect.")).closest("li")!;
    expect(item.textContent).toContain("If you just added Semper in ChatGPT, its page shows a word. Pick that word.");
    fireEvent.click(within(item).getByRole("button", { name: "Deny" }));
    await waitFor(() => expect(denied).toHaveLength(1));
    expect(denied[0]).toMatchObject({ provider: "openai-dots" });
    expect(allowed).toHaveLength(0);
  });

  it("says why Semper refused a click, and keeps the item", async () => {
    const why = "No page shows that word, so nothing was connected. Add the connector again, then pick the word its page shows.";
    const { data } = withRequests([request()], { quiet: true, refuse: why });
    renderAt("/", data);
    const item = (await screen.findByText("Claude Duet wants to connect.")).closest("li")!;
    fireEvent.click(within(item).getByRole("radio", { name: "cedar" }));
    fireEvent.click(within(item).getByRole("button", { name: "Allow" }));
    expect(await within(item).findByText(why)).toBeTruthy();
  });

  it("drops a pick whose word is gone, and keeps one that is still there", async () => {
    const { data, change } = withRequests([request()], { quiet: true });
    renderAt("/", data);
    const item = (await screen.findByText("Claude Duet wants to connect.")).closest("li")!;
    fireEvent.click(within(item).getByRole("radio", { name: "otter" }));
    change([request({ id: "creq_2", words: ["apple", "badger", "cedar", "maple", "otter", "quartz", "violin"] })]);
    await within(item).findByRole("radio", { name: "apple" });
    expect((within(item).getByRole("radio", { name: "otter" }) as HTMLInputElement).checked).toBe(true);
    change([request({ id: "creq_3", words: ["apple", "badger", "cedar"] })]);
    await waitFor(() => expect(within(item).queryByRole("radio", { name: "otter" })).toBeNull());
    expect((within(item).getByRole("button", { name: "Allow" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("says when a page goes back to a program on the computer it is open on", async () => {
    const { data } = withRequests([request({ provider: "mcp-agent", name: "Another MCP agent", redirectHosts: ["127.0.0.1:5111"], local: true })], { quiet: true });
    renderAt("/", data);
    const item = (await screen.findByText("Another MCP agent wants to connect.")).closest("li")!;
    expect(item.textContent).toContain("Back to 127.0.0.1:5111, a program on the computer the page is open on.");
  });

  it("leaves out a request past its end", async () => {
    const { data } = withRequests([request({ expiresAt: timestampFromDate(today(9, 3)) })], { quiet: true });
    renderAt("/", data);
    expect(await screen.findByText("nothing needs you")).toBeTruthy();
    expect(screen.queryByText("Claude Duet wants to connect.")).toBeNull();
  });
});

describe("A request to connect, in the setup sheet", () => {
  async function openSheet(data: SemperData) {
    renderAt("/settings", data);
    const row = await screen.findByRole("listitem", { name: "Claude Duet" });
    fireEvent.click(await within(row).findByRole("button", { name: "Set up" }));
    const sheet = await within(row).findByRole("region", { name: "Claude Duet setup" });
    fireEvent.click(within(sheet).getByRole("button", { name: "Turn on Claude Duet" }));
    const step = within(sheet).getByRole("listitem", { name: "Add Semper in Claude, then allow it here" });
    await waitFor(() => expect(step.dataset.step).toBe("now"));
    return { sheet, step };
  }

  it("says what will happen before a request comes, with no code to make or type", async () => {
    const { sheet, step } = await openSheet(withRequests([]).data);
    expect(step.textContent).toContain(
      "When you add Semper in Claude, its page shows a word and waits. Pick that word here or in your Inbox, then click Allow.",
    );
    expect(within(step).queryByRole("button", { name: "Allow" })).toBeNull();
    expect(within(sheet).queryByRole("button", { name: "Approve a connection" })).toBeNull();
  });

  it("shows the platform's request in step 2, and Allow sends the picked word", async () => {
    const { data, allowed } = withRequests([request(), request({ id: "creq_2", provider: "openai-dots", name: "OpenAI dots" })]);
    const { step } = await openSheet(data);
    const card = (await within(step).findByText("Claude Duet wants to connect.")).closest("[data-request]") as HTMLElement;
    expect(within(card).getAllByRole("radio")).toHaveLength(6);
    // Only this platform's request: dots' waits in its own sheet and the Inbox.
    expect(within(step).queryByText("OpenAI dots wants to connect.")).toBeNull();
    fireEvent.click(within(card).getByRole("radio", { name: "otter" }));
    fireEvent.click(within(card).getByRole("button", { name: "Allow" }));
    await waitFor(() => expect(allowed).toHaveLength(1));
    expect(allowed[0]).toMatchObject({ provider: "claude-duet", match: "otter" });
  });
});
