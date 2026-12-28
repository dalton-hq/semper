import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import type { SemperData } from "../lib/data";
import { today } from "../test/build";

const now = today(9, 4);

afterEach(() => {
  window.localStorage.clear();
});

function renderAt(path: string, data: SemperData = demoData(now, { everyAsk: true })) {
  const history = createMemoryHistory({ initialEntries: [path] });
  render(<App data={data} since={new Date(now.getTime() - 7 * 86_400_000)} now={now} history={history} demo />);
  return history;
}

const updatesLink = () => screen.getByRole("link", { name: /^Updates/ });

describe("Updates (DECISIONS 149)", () => {
  it("has one quiet row under the Inbox, with the number of new updates as text, never the needs-you badge", async () => {
    renderAt("/");
    await screen.findByRole("list", { name: "Agents" });
    await waitFor(() => expect(within(updatesLink()).getByLabelText("3 new").textContent).toBe("3"));
    const count = within(updatesLink()).getByLabelText("3 new");
    expect(count.className).toContain("count-quiet");
    // Updates are never asks: the Inbox does not list them.
    expect(screen.queryByText(/updated to 0\.21\.1/)).toBeNull();
  });

  it("lists tools' and agents' changes by day, newest first, and marks them seen once opened", async () => {
    const base = demoData(now, { everyAsk: true });
    const markUpdatesSeen = vi.fn(base.markUpdatesSeen);
    renderAt("/updates", { ...base, markUpdatesSeen });
    const today = await screen.findByRole("region", { name: "Today" });
    const rows = within(today).getAllByRole("listitem");
    expect(rows.map((r) => r.querySelector(".upd-text")?.textContent)).toEqual([
      "blog Its description changed.",
      "Hermes updated to 0.21.1.",
      "research Weekly brief runs on a new schedule: Mondays at 09:00.",
    ]);
    // What was new keeps its word on this visit.
    expect(rows.every((r) => r.getAttribute("data-new") === "true")).toBe(true);
    // A tool's update says whether Semper still works with it, with the tool's own light and release notes.
    const hermes = rows[1]!;
    expect(within(hermes).getByText("It was 0.21.0.")).toBeTruthy();
    expect(within(hermes).getByText(/Semper still reads Hermes\./)).toBeTruthy();
    const yesterday = screen.getByRole("region", { name: "Yesterday" });
    expect(within(yesterday).getByRole("link", { name: "Claude Desktop release notes" }).getAttribute("href")).toBe(
      "https://support.claude.com/en/articles/12138966-release-notes",
    );
    expect(within(yesterday).getByRole("link", { name: "triage" }).getAttribute("href")).toBe("/agent/claude%3Ademo-triage");
    // An agent Semper no longer has is named by what the update kept, without a link.
    expect(screen.getByText("digest").closest("a")).toBeNull();

    await waitFor(() => expect(markUpdatesSeen).toHaveBeenCalledTimes(1));
    expect(markUpdatesSeen.mock.calls[0]![0]).toMatchObject({ throughSeq: 100n });
    await waitFor(() => expect(within(updatesLink()).queryByLabelText(/new$/)).toBeNull());
    expect(within(screen.getByRole("region", { name: "Today" })).getAllByRole("listitem")[0]!.getAttribute("data-new")).toBe("true");
  });

  it("says so when nothing changed yet", async () => {
    const base = demoData(now, { everyAsk: true });
    const empty: SemperData = { ...base, listUpdates: async (req, opts) => ({ ...(await base.listUpdates(req, opts)), updates: [] }) };
    renderAt("/updates", empty);
    expect(await screen.findByText("Nothing has changed yet.")).toBeTruthy();
  });

  it("shows an agent's own updates in its Details, with a way to all of them", async () => {
    renderAt("/agent/hermes:demo-research");
    fireEvent.click(await screen.findByRole("button", { name: "Details" }));
    const section = await screen.findByRole("region", { name: "Updates" });
    expect(within(section).getByText("Weekly brief runs on a new schedule: Mondays at 09:00.")).toBeTruthy();
    expect(within(section).getByText("It was Fridays at 16:00.")).toBeTruthy();
    expect(within(section).getByRole("link", { name: "All updates" }).getAttribute("href")).toBe("/updates");
  });

  it("has no Updates section in Details for an agent whose setup never changed", async () => {
    renderAt("/agent/hermes:demo-social");
    fireEvent.click(await screen.findByRole("button", { name: "Details" }));
    await screen.findByRole("heading", { name: "Recent runs" });
    expect(screen.queryByRole("region", { name: "Updates" })).toBeNull();
  });

  it("is in the jump list with the other views", async () => {
    const history = renderAt("/");
    await screen.findByRole("list", { name: "Agents" });
    fireEvent.keyDown(window, { key: "k", metaKey: true });
    const input = screen.getByRole("combobox", { name: "Jump to an agent, a chat, a view or an output" });
    fireEvent.change(input, { target: { value: "upda" } });
    fireEvent.click(await screen.findByRole("option", { name: /Updates/ }));
    await waitFor(() => expect(history.location.pathname).toBe("/updates"));
  });

  it("says each tool's version in Settings, Connections, or why it cannot", async () => {
    renderAt("/settings");
    const hermes = await screen.findByRole("listitem", { name: "Hermes Agent" });
    await waitFor(() => expect(within(hermes).getByText(/^Version 0\.21\.1, updated from 0\.21\.0 at /)).toBeTruthy());
    const claude = screen.getByRole("listitem", { name: "Claude Managed Agents" });
    expect(within(claude).getByText(/Claude does not say its version, so Semper cannot tell when it changes\./)).toBeTruthy();
    expect(within(claude).getByRole("link", { name: "Release notes" }).getAttribute("href")).toBe("https://platform.claude.com/docs/en/release-notes/overview");
  });

  it("says nothing about the version of a tool that is not connected", async () => {
    renderAt("/settings", demoData(now, { notConnected: ["hermes"] }));
    const hermes = await screen.findByRole("listitem", { name: "Hermes Agent" });
    expect(await within(hermes).findByText("Not connected")).toBeTruthy();
    expect(within(hermes).queryByText(/Version|version/)).toBeNull();
  });
});
