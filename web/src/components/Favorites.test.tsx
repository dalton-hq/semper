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

function renderAt(path: string, data: SemperData = demoData(now)) {
  const history = createMemoryHistory({ initialEntries: [path] });
  render(<App data={data} since={new Date(now.getTime() - 7 * 86_400_000)} now={now} history={history} demo />);
  return history;
}

const rowNames = (list: HTMLElement) => within(list).getAllByRole("link").map((l) => l.querySelector(".sb-agent-name")?.textContent ?? "");

describe("Favorites in the sidebar (DECISIONS 114)", () => {
  it("has no Favorites section until something is starred", async () => {
    renderAt("/");
    await screen.findByRole("list", { name: "Agents" });
    expect(screen.queryByRole("list", { name: "Favorites" })).toBeNull();
    expect(screen.queryByRole("heading", { name: "Favorites" })).toBeNull();
  });

  it("puts Favorites above Groups and Agents, in the order starred, each listed once", async () => {
    // Idle agents: one that works or needs you sits in Active instead (DECISIONS 186).
    const data = demoData(now, { favorites: ["hermes:demo-research", "claude:demo-blog"] });
    renderAt("/", data);
    const favs = await screen.findByRole("list", { name: "Favorites" });
    expect(rowNames(favs)).toEqual(["research", "blog"]);
    const agents = rowNames(screen.getByRole("list", { name: "Agents" }));
    expect(agents).not.toContain("research");
    expect(agents).not.toContain("blog");
    const heading = screen.getByRole("heading", { name: "Favorites" });
    const agentsHeading = screen.getByRole("heading", { name: "Agents" });
    expect(heading.compareDocumentPosition(agentsHeading) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("keeps a starred agent's light and preview exactly like its row in Agents", async () => {
    renderAt("/");
    const agents = await screen.findByRole("list", { name: "Agents" });
    const before = within(agents).getByRole("link", { name: /^research/ });
    const html = before.innerHTML;
    const name = before.getAttribute("aria-label") ?? before.textContent;
    fireEvent.click(within(agents).getByRole("button", { name: "Add research to favorites" }));
    const favs = await screen.findByRole("list", { name: "Favorites" });
    const after = within(favs).getByRole("link", { name: /^research/ });
    expect(after.innerHTML).toBe(html);
    expect(after.getAttribute("aria-label") ?? after.textContent).toBe(name);
    expect(after.getAttribute("data-needs")).toBe(before.getAttribute("data-needs"));
  });

  it("stars from a row's star and unstars from it, which says what it does", async () => {
    const base = demoData(now);
    const setFavorite = vi.fn(base.setFavorite);
    renderAt("/", { ...base, setFavorite });
    const agents = await screen.findByRole("list", { name: "Agents" });
    const star = within(agents).getByRole("button", { name: "Add research to favorites" });
    expect(star.getAttribute("title")).toBe("Add research to favorites");
    fireEvent.click(star);
    await waitFor(() => expect(setFavorite).toHaveBeenCalledWith(expect.objectContaining({ botKey: "hermes:demo-research", starred: true })));
    const favs = await screen.findByRole("list", { name: "Favorites" });
    const off = within(favs).getByRole("button", { name: "Remove research from favorites" });
    expect(off.closest("li")?.hasAttribute("data-starred")).toBe(true);
    fireEvent.click(off);
    await waitFor(() => expect(screen.queryByRole("list", { name: "Favorites" })).toBeNull());
    expect(rowNames(screen.getByRole("list", { name: "Agents" }))).toContain("research");
  });

  it("does not open the agent when its star is clicked", async () => {
    const history = renderAt("/");
    const agents = await screen.findByRole("list", { name: "Agents" });
    fireEvent.click(within(agents).getByRole("button", { name: "Add blog to favorites" }));
    await screen.findByRole("list", { name: "Favorites" });
    expect(history.location.pathname).toBe("/");
  });

  it("draws the star as a tool icon beside the row's link, not as its light", async () => {
    renderAt("/", demoData(now, { favorites: ["claude:demo-blog"] }));
    const favs = await screen.findByRole("list", { name: "Favorites" });
    const star = within(favs).getByRole("button", { name: "Remove blog from favorites" });
    expect(star.closest("a")).toBeNull();
    expect(star.querySelector("svg[data-filled]")).toBeTruthy();
    expect(star.closest("li")?.querySelector(".light-slot .light-shape")).toBeTruthy();
    expect(star.querySelector(".light-shape")).toBeNull();
  });

  it("stars a saved group from its row, and the group leaves Groups", async () => {
    const data = demoData(now);
    const g = (await data.saveGroup({ name: "Writers", memberBotKeys: ["claude:demo-blog", "hermes:demo-social"] })).group!;
    renderAt("/", data);
    const groups = await screen.findByRole("list", { name: "Saved groups" });
    fireEvent.click(within(groups).getByRole("button", { name: "Add Writers to favorites" }));
    const favs = await screen.findByRole("list", { name: "Favorites" });
    expect(within(favs).getByRole("link", { name: /Writers/ }).getAttribute("href")).toBe(`/group/${g.id}`);
    expect(within(screen.getByRole("list", { name: "Saved groups" })).queryByRole("link", { name: /Writers/ })).toBeNull();
  });

  it("leaves a starred agent out once it leaves its provider", async () => {
    const data = demoData(now, { favorites: ["claude:demo-blog"] });
    const snap = data.getSnapshot.bind(data);
    data.getSnapshot = async (req, o) => {
      const s = await snap(req, o);
      for (const b of s.bots) if (b.botKey === "claude:demo-blog") b.gone = true;
      return s;
    };
    renderAt("/", data);
    await screen.findByRole("list", { name: "Agents" });
    expect(screen.queryByRole("list", { name: "Favorites" })).toBeNull();
  });

  it("says why when a star is refused", async () => {
    const base = demoData(now);
    renderAt("/", {
      ...base,
      setFavorite: async () => {
        const { ConnectError, Code } = await import("@connectrpc/connect");
        throw new ConnectError("blog was removed from Grok Bot, so it cannot be starred.", Code.FailedPrecondition);
      },
    });
    const agents = await screen.findByRole("list", { name: "Agents" });
    fireEvent.click(within(agents).getByRole("button", { name: "Add blog to favorites" }));
    expect((await screen.findByRole("alert")).textContent).toBe("blog was removed from Grok Bot, so it cannot be starred.");
    await waitFor(() => expect(screen.queryByRole("list", { name: "Favorites" })).toBeNull());
  });
});

describe("The star in a thread's top bar (DECISIONS 114)", () => {
  it("stars and unstars the agent on screen", async () => {
    renderAt("/agent/hermes%3Ademo-research");
    await screen.findByRole("heading", { level: 1, name: "research" });
    const bar = document.querySelector(".topbar") as HTMLElement;
    fireEvent.click(within(bar).getByRole("button", { name: "Add research to favorites" }));
    const favs = await screen.findByRole("list", { name: "Favorites" });
    expect(rowNames(favs)).toEqual(["research"]);
    const off = await within(bar).findByRole("button", { name: "Remove research from favorites" });
    expect(off.hasAttribute("data-starred")).toBe(true);
    fireEvent.click(off);
    await waitFor(() => expect(screen.queryByRole("list", { name: "Favorites" })).toBeNull());
  });

  it("stars a group from its page, and has no star for an archived one", async () => {
    const data = demoData(now);
    const g = (await data.saveGroup({ name: "Writers", memberBotKeys: ["claude:demo-blog"] })).group!;
    const old = (await data.saveGroup({ name: "Old team", memberBotKeys: ["claude:demo-blog"] })).group!;
    await data.archiveGroup({ groupId: old.id, archived: true });
    const history = renderAt(`/group/${g.id}`, data);
    await screen.findByRole("heading", { level: 1, name: "Writers" });
    fireEvent.click(within(document.querySelector(".topbar") as HTMLElement).getByRole("button", { name: "Add Writers to favorites" }));
    const favs = await screen.findByRole("list", { name: "Favorites" });
    expect(rowNames(favs)).toEqual(["Writers"]);
    await history.push(`/group/${old.id}`);
    await screen.findByRole("heading", { level: 1, name: "Old team" });
    expect(within(document.querySelector(".topbar") as HTMLElement).queryByRole("button", { name: /favorites/ })).toBeNull();
  });
});

describe("Favorites on the demo source", () => {
  it("starts with blog starred on plain Vite, so the section shows", async () => {
    const snap = await demoData(now, { everyAsk: true }).getSnapshot({});
    expect(snap.favorites.map((f) => f.botKey)).toEqual(["claude:demo-blog"]);
    expect((await demoData(now).getSnapshot({})).favorites).toEqual([]);
  });

  it("answers like the daemon: the same refusals, a new star last, a second star in its place, an event per change", async () => {
    const data = demoData(now);
    const refusal = (p: Promise<unknown>) => p.then(() => "", (e: Error) => e.message);
    expect(await refusal(data.setFavorite({ starred: true }))).toContain("Say which agent or group to star.");
    expect(await refusal(data.setFavorite({ botKey: "claude:demo-blog", groupId: "grp_1", starred: true }))).toContain(
      "Star one agent or one group at a time.",
    );
    expect(await refusal(data.setFavorite({ botKey: "hermes:nobody", starred: true }))).toContain("Semper does not know the agent hermes:nobody.");
    expect(await refusal(data.setFavorite({ groupId: "grp_none", starred: true }))).toContain("There is no such group.");
    const old = (await data.saveGroup({ name: "Old team", memberBotKeys: ["claude:demo-blog"] })).group!;
    await data.archiveGroup({ groupId: old.id, archived: true });
    expect(await refusal(data.setFavorite({ groupId: old.id, starred: true }))).toContain("Old team is archived. Restore it to star it.");

    const first = (await data.setFavorite({ botKey: "hermes:demo-social", starred: true })).favorite!;
    await data.setFavorite({ botKey: "claude:demo-blog", starred: true });
    const again = (await data.setFavorite({ botKey: "hermes:demo-social", starred: true })).favorite!;
    expect(again.starredAt).toEqual(first.starredAt);
    expect((await data.getSnapshot({})).favorites.map((f) => f.botKey)).toEqual(["hermes:demo-social", "claude:demo-blog"]);
    const off = (await data.setFavorite({ botKey: "hermes:demo-social", starred: false })).favorite!;
    expect(off.starred).toBe(false);
    expect((await data.getSnapshot({})).favorites.map((f) => f.botKey)).toEqual(["claude:demo-blog"]);

    const types: string[] = [];
    const ctrl = new AbortController();
    const seen = (async () => {
      for await (const ev of data.watchEvents({ afterSeq: 0n }, { signal: ctrl.signal })) {
        if (ev.entity.case === "favorite") types.push(ev.type);
        if (types.length === 3) break;
      }
    })();
    await seen;
    ctrl.abort();
    expect(types).toEqual(["favorite.starred", "favorite.starred", "favorite.unstarred"]);
  });
});
