import { afterEach, describe, expect, it } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "./App";
import { demoData } from "./demo/snapshot";
import type { SemperData } from "./lib/data";
import { create } from "@bufbuild/protobuf";
import { ProviderHealth, ProviderStatusSchema } from "./gen/semper/v1/semper_pb";
import { today } from "./test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

function renderAt(path: string, data: SemperData = demoData(now)) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return { history, ...render(<App data={data} since={since} now={now} history={history} demo />) };
}

describe("Sidebar", () => {
  it("lists agents that need you first, then working, then by recent activity, with counts", async () => {
    renderAt("/");
    // What needs you or works sits in Active (DECISIONS 186); the rest under Agents, in the same order.
    const active = await screen.findByRole("list", { name: "Active" });
    const rows = within(active).getAllByRole("link");
    expect(rows.map((r) => r.querySelector(".sb-agent-name")?.textContent)).toEqual(["social", "muninn", "standup", "inbox"]);
    const rest = within(screen.getByRole("list", { name: "Agents" })).getAllByRole("link");
    expect(rest.map((r) => r.querySelector(".sb-agent-name")?.textContent)).toEqual(["blog", "triage", "research"]);
    expect(rows[2]!.querySelector(".count")?.textContent).toBe("2");
    expect(rows[2]!.getAttribute("href")).toBe("/agent/claude-duet%3Astandup");
    expect(within(rows[0]!).getByText("Publish the weekly changelog post to the company page?")).toBeTruthy();
  });

  it("shows the Inbox count, the provider line and Settings", async () => {
    renderAt("/");
    const inbox = await screen.findByRole("link", { name: /^Inbox/ });
    expect(await within(inbox).findByText("4")).toBeTruthy();
    // A provider that is fine is its quiet tile and name; its state is in its label, for hover and screen readers.
    const conns = screen.getByRole("list", { name: "Connections" });
    expect(within(conns).getByRole("button", { name: /^Hermes: connected, checked/ })).toBeTruthy();
    expect(screen.queryByText(/Hermes, checked/)).toBeNull();
    expect(screen.getByRole("button", { name: /^Settings/ })).toBeTruthy();
    expect(screen.getByText("Demo data. Replies are scripted.")).toBeTruthy();
  });

  it("opens the jump list from a search icon in its header, next to Hide agents, not from a row", async () => {
    renderAt("/");
    await screen.findByRole("list", { name: "Agents" });
    const nav = screen.getByRole("navigation", { name: "Agents and views" });
    const head = nav.querySelector(".sb-head") as HTMLElement;
    const search = within(head).getByRole("button", { name: "Jump to an agent (⌘K)" });
    expect(search.getAttribute("title")).toBe("Jump to an agent (⌘K)");
    expect(search.querySelector("svg")).toBeTruthy();
    expect(search.textContent).toBe("");
    // The search icon sits just before the sidebar button, the wordmark first.
    const controls = Array.from(head.querySelectorAll("a, button")).map((e) => e.getAttribute("aria-label"));
    expect(controls).toEqual(["Semper, go to the Inbox", "Jump to an agent (⌘K)", "Hide agents"]);
    // No full-width row for it any more.
    expect(within(nav).queryByText("Jump to an agent")).toBeNull();
    fireEvent.click(search);
    expect(screen.getByRole("combobox", { name: "Jump to an agent, a chat, a view or an output" })).toBeTruthy();
  });
});

describe("The provider line", () => {
  it("follows GetProviderStatus, so it does not stay at not checked yet after a daemon restart", async () => {
    const demo = demoData(now);
    const data: SemperData = {
      ...demo,
      // The snapshot was read before the first poll: no health, no time.
      async getSnapshot(req, opts) {
        const snap = await demo.getSnapshot(req, opts);
        snap.providers = [create(ProviderStatusSchema, { provider: "hermes", credentialSource: "mock" })];
        return snap;
      },
    };
    renderAt("/", data);
    expect(await screen.findByRole("button", { name: "Hermes: connected, checked 4 s ago" })).toBeTruthy();
    expect(screen.queryByText(/not checked yet/)).toBeNull();
  });

  it("spends words only on a provider that has a problem, and its button opens Settings", async () => {
    const demo = demoData(now);
    const data: SemperData = {
      ...demo,
      async getProviderStatus(req, opts) {
        const res = await demo.getProviderStatus(req, opts);
        res.providers = res.providers.map((p) => create(ProviderStatusSchema, { ...p, health: ProviderHealth.AUTH_EXPIRED }));
        return res;
      },
    };
    renderAt("/", data);
    const line = await screen.findByText("Hermes refused Semper's key. Connect it again in Settings.");
    expect(line.closest("[role=status]")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: /^Hermes: / }));
    expect(await screen.findByRole("dialog", { name: "Settings" })).toBeTruthy();
  });

  it("says, quietly, when a provider's agents are asleep: a quiet light, no alert, no Inbox notice", async () => {
    const demo = demoData(now);
    const data: SemperData = {
      ...demo,
      async getProviderStatus(req, opts) {
        const res = await demo.getProviderStatus(req, opts);
        res.providers = res.providers.map((p) =>
          p.provider === "hermes" ? create(ProviderStatusSchema, { ...p, health: ProviderHealth.ASLEEP, reason: "asleep" }) : p,
        );
        return res;
      },
    };
    renderAt("/", data);
    const line = await screen.findByText("Hermes's agents are asleep. They wake when one runs or when you open one.");
    const row = line.closest("[role=status]") as HTMLElement;
    expect(row).toBeTruthy();
    expect(row.getAttribute("data-tone")).toBeNull();
    expect(row.querySelector("[data-shape=streak-hollow]")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Hermes: asleep" }).getAttribute("data-tone")).toBeNull();
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
  });
});

describe("Inbox", () => {
  it("lists what needs you, soonest first, each opening its thread", async () => {
    renderAt("/");
    const list = await screen.findByRole("list", { name: "Needs you, soonest first" });
    // Each row's own link; answers and Open in its app sit under it.
    const items = Array.from(list.querySelectorAll<HTMLAnchorElement>("a.inbox-item"));
    // The name is the card's text after the agent's mark (DECISIONS 145).
    const name = (i: HTMLElement) => Array.from(i.querySelector(".inbox-agent")?.childNodes ?? []).find((n) => n.nodeType === Node.TEXT_NODE)?.textContent;
    expect(items.map(name)).toEqual(["standup", "social", "standup", "muninn"]);
    expect(items.every((i) => i.querySelector(".inbox-agent .agent-mark") !== null)).toBe(true);
    expect(within(items[0]!).getByText("May I post the team notes in #team?")).toBeTruthy();
    expect(items[0]!.getAttribute("href")).toBe("/run/demo-standup-1");
    // A missed deadline has no run: it opens the agent.
    expect(items[2]!.getAttribute("href")).toBe("/agent/claude-duet%3Astandup");
  });

  it("says so in one calm line when nothing needs you", async () => {
    const demo = demoData(now);
    const calm: SemperData = {
      ...demo,
      async getSnapshot(req, opts) {
        const snap = await demo.getSnapshot(req, opts);
        snap.interrupts = [];
        return snap;
      },
    };
    renderAt("/", calm);
    expect(await screen.findByText(/Nothing needs you/)).toBeTruthy();
  });
});

describe("Sidebar width", () => {
  afterEach(() => window.localStorage.clear());

  function app(): HTMLElement {
    return document.querySelector(".app") as HTMLElement;
  }

  it("resizes with the arrow keys on its edge, and remembers the width", async () => {
    renderAt("/");
    const edge = await screen.findByRole("separator", { name: "Resize the sidebar" });
    expect(edge.getAttribute("aria-valuenow")).toBe("264");
    fireEvent.keyDown(edge, { key: "ArrowRight" });
    expect(edge.getAttribute("aria-valuenow")).toBe("280");
    expect(app().style.getPropertyValue("--sidebar-width")).toBe("280px");
    expect(window.localStorage.getItem("semper.sidebarWidth")).toBe("280");
    fireEvent.keyDown(edge, { key: "Home" });
    expect(edge.getAttribute("aria-valuenow")).toBe(edge.getAttribute("aria-valuemin"));
  });

  it("follows the pointer while you drag its edge, between a least and a most", async () => {
    renderAt("/");
    const edge = await screen.findByRole("separator", { name: "Resize the sidebar" });
    fireEvent.mouseDown(edge, { button: 0, clientX: 264 });
    fireEvent.mouseMove(window, { clientX: 330 });
    expect(app().style.getPropertyValue("--sidebar-width")).toBe("330px");
    fireEvent.mouseMove(window, { clientX: 2000 });
    expect(edge.getAttribute("aria-valuenow")).toBe(edge.getAttribute("aria-valuemax"));
    fireEvent.mouseUp(window, { clientX: 2000 });
    fireEvent.mouseMove(window, { clientX: 300 });
    expect(edge.getAttribute("aria-valuenow")).toBe(edge.getAttribute("aria-valuemax"));
  });

  it("goes back to the default width on a double-click", async () => {
    window.localStorage.setItem("semper.sidebarWidth", "380");
    renderAt("/");
    const edge = await screen.findByRole("separator", { name: "Resize the sidebar" });
    expect(edge.getAttribute("aria-valuenow")).toBe("380");
    fireEvent.doubleClick(edge);
    expect(edge.getAttribute("aria-valuenow")).toBe("264");
  });

  it("ignores a stored width it cannot use", async () => {
    window.localStorage.setItem("semper.sidebarWidth", "lots");
    renderAt("/");
    const edge = await screen.findByRole("separator", { name: "Resize the sidebar" });
    expect(edge.getAttribute("aria-valuenow")).toBe("264");
  });
});

describe("Routes", () => {
  it("sends old addresses to the new ones", async () => {
    const { history } = renderAt("/agents/claude:demo-blog");
    expect(await screen.findByRole("heading", { level: 1, name: "blog" })).toBeTruthy();
    expect(history.location.pathname).toBe("/agent/claude%3Ademo-blog");
  });

  it("says when there is no such agent", async () => {
    renderAt("/agent/hermes:nobody");
    expect(await screen.findByText("Semper does not know this agent.")).toBeTruthy();
  });
});
