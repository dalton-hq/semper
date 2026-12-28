import { afterEach, describe, expect, it } from "vitest";
import { render, screen, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import type { SemperData } from "../lib/data";
import { today } from "../test/build";

const now = today(9, 4);

afterEach(() => {
  window.localStorage.clear();
});

function renderAt(path: string, data: SemperData = demoData(now)) {
  const history = createMemoryHistory({ initialEntries: [path] });
  render(<App data={data} since={new Date(now.getTime() - 7 * 86_400_000)} now={now} history={history} demo />);
  return history;
}

const rowNames = (list: HTMLElement) => within(list).getAllByRole("link").map((l) => l.querySelector(".sb-agent-name")?.textContent ?? "");

const follows = (a: HTMLElement, b: HTMLElement) => Boolean(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING);

describe("Active in the sidebar (DECISIONS 186)", () => {
  it("lists the agents that work or need you, needs you first, and nowhere else", async () => {
    renderAt("/");
    const active = await screen.findByRole("list", { name: "Active" });
    // The demo: muninn, standup and social need you; inbox is working.
    expect(rowNames(active).slice(-1)).toEqual(["inbox"]);
    expect(new Set(rowNames(active))).toEqual(new Set(["muninn", "standup", "social", "inbox"]));
    const agents = rowNames(screen.getByRole("list", { name: "Agents" }));
    for (const name of ["muninn", "standup", "social", "inbox"]) expect(agents).not.toContain(name);
    expect(agents).toContain("research");
  });

  it("comes first: Active, Favorites, Groups, Agents", async () => {
    renderAt("/", demoData(now, { favorites: ["hermes:demo-research"] }));
    const active = await screen.findByRole("heading", { name: "Active" });
    const favorites = screen.getByRole("heading", { name: "Favorites" });
    const groups = screen.getByText("Groups", { selector: "summary" });
    const agents = screen.getByRole("heading", { name: "Agents" });
    expect(follows(active, favorites)).toBe(true);
    expect(follows(favorites, groups)).toBe(true);
    expect(follows(groups, agents)).toBe(true);
  });

  it("takes a starred agent from Favorites while it is active, and keeps its star filled", async () => {
    renderAt("/", demoData(now, { favorites: ["hermes:demo-social", "hermes:demo-research"] }));
    const active = await screen.findByRole("list", { name: "Active" });
    const star = within(active).getByRole("button", { name: "Remove social from favorites" });
    expect(star.closest("li")?.hasAttribute("data-starred")).toBe(true);
    expect(rowNames(screen.getByRole("list", { name: "Favorites" }))).toEqual(["research"]);
  });

  it("stars an active agent from its row in Active", async () => {
    renderAt("/");
    const active = await screen.findByRole("list", { name: "Active" });
    expect(within(active).getByRole("button", { name: "Add inbox to favorites" })).toBeTruthy();
  });
});
