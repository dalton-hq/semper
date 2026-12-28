import { describe, expect, it } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { today } from "../test/build";
import { withGroupChats } from "../test/chats";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

function renderAt(path: string, data = demoData(now)) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return render(<App data={data} since={since} now={now} history={history} demo />);
}

// A number circle and a pulsing light say the same thing. One signal per row: the light says the state; a number is
// added, as quiet text, only when two or more things wait.
describe("A sidebar row's needs-you signal", () => {
  it("shows the light alone for one thing, and a quiet number for two or more", async () => {
    renderAt("/");
    // Both need you, so both sit in Active (DECISIONS 186).
    const agents = await screen.findByRole("list", { name: "Active" });
    const social = within(agents).getByRole("link", { name: /social/ });
    expect(social.querySelector("[data-shape='dot-ring']")).toBeTruthy();
    expect(social.querySelector(".count")).toBeNull();
    expect(within(social).getByText(/1 thing needs you/)).toBeTruthy();

    const standup = within(agents).getByRole("link", { name: /standup/ });
    const count = standup.querySelector(".count");
    expect(count?.textContent).toBe("2");
    expect(count?.classList.contains("count-quiet")).toBe(true);
    expect(within(standup).getByText(/2 things need you/)).toBeTruthy();
  });

  it("keeps the Inbox's total as its filled count", async () => {
    renderAt("/");
    await screen.findByRole("list", { name: "Agents" });
    const inbox = screen.getAllByRole("link", { name: /^Inbox/ }).find((l) => l.classList.contains("sb-link"));
    const total = inbox?.querySelector(".count");
    expect(total).toBeTruthy();
    expect(total?.classList.contains("count-quiet")).toBe(false);
  });
});

// One Groups section holds three kinds, each named with where it lives:
// a platform's own group chats, Semper's saved groups, and quick groups, the
// messages sent to several agents this week (DECISIONS 146).
describe("Groups in the sidebar: three kinds in one place", () => {
  it("lists group chats, saved groups and quick groups under Groups, each kind with where it lives, before Agents", async () => {
    renderAt("/", withGroupChats(demoData(now, { everyAsk: true }), now));
    const section = await screen.findByRole("group", { name: "Groups" });
    const chats = await within(section).findByRole("list", { name: "Group chats" });
    const saved = within(section).getByRole("list", { name: "Saved groups" });
    const quick = await within(section).findByRole("list", { name: "Quick groups" });
    const agents = screen.getByRole("list", { name: "Agents" });
    // In this order, and Agents after them.
    expect(chats.compareDocumentPosition(saved) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(saved.compareDocumentPosition(quick) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(quick.compareDocumentPosition(agents) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    // Each kind says where it lives.
    expect(Array.from(section.querySelectorAll(".sb-kind-label")).map((n) => n.textContent)).toEqual([
      "Group chatsin their own app",
      "Saved groupsin Semper",
      "Quick groupsthis week",
    ]);
    // Group chats: the platform's, drawn with their members' makers, not in Agents.
    expect(within(chats).getAllByRole("link").map((l) => l.querySelector(".sb-agent-name")?.textContent)).toEqual(["launch", "reliability"]);
    expect(within(agents).queryByRole("link", { name: /^launch/ })).toBeNull();
    const launch = within(chats).getAllByRole("link")[0]!;
    // One member is Claude's, the other Hermes Agent's: both logos.
    expect(Array.from(launch.querySelectorAll(".agent-mark[data-group] .logo")).map((n) => n.getAttribute("data-platform"))).toEqual(["claude", "hermesagent"]);
    expect(within(launch).getByText(/, group chat,/)).toBeTruthy();
    // A saved group: its members' mark and how many agents.
    const team = within(saved).getByRole("link", { name: /Launch team/ });
    expect(team.querySelector(".agent-mark[data-group]")).toBeTruthy();
    expect(within(team).getByText("3 agents")).toBeTruthy();
    // A quick group: who it went to, the message, and its own page.
    const sent = within(quick).getByRole("link", { name: /research and triage/ });
    expect(sent.getAttribute("href")).toBe("/sent/demo-quick-1");
    expect(within(sent).getByText("What broke this week? One line each.")).toBeTruthy();
    expect(sent.querySelector(".agent-mark[data-group]")).toBeTruthy();
    expect(within(sent).getByText(/, quick group to 2 agents/)).toBeTruthy();
  });

  it("makes a group from one quiet plus on the Groups heading, saying what each way makes, even with no group yet", async () => {
    renderAt("/");
    await screen.findByRole("list", { name: "Agents" });
    const section = screen.getByRole("group", { name: "Groups" });
    expect(within(section).queryByRole("list", { name: "Group chats" })).toBeNull();
    expect(within(section).queryByRole("list", { name: "Quick groups" })).toBeNull();
    // No rows for actions: one button, and its menu only when asked.
    expect(screen.queryByRole("link", { name: /New group/ })).toBeNull();
    const plus = screen.getByRole("button", { name: "Make a group" });
    expect(plus.getAttribute("aria-haspopup")).toBe("menu");
    fireEvent.click(plus);
    const menu = screen.getByRole("menu", { name: "Make a group" });
    const items = within(menu).getAllByRole("menuitem");
    expect(items.map((i) => i.textContent)).toEqual(["New groupSaved, to message again", "Quick groupPick agents, send one message"]);
    expect(items.map((i) => i.getAttribute("href"))).toEqual(["/groups/new", "/new?several=1"]);
    // Escape closes it and gives the focus back to the plus.
    fireEvent.keyDown(menu, { key: "Escape" });
    expect(screen.queryByRole("menu", { name: "Make a group" })).toBeNull();
    expect(document.activeElement).toBe(plus);
  });

  it("opens New chat with the agent picker for a quick group", async () => {
    renderAt("/");
    fireEvent.click(await screen.findByRole("button", { name: "Make a group" }));
    fireEvent.click(screen.getByRole("menuitem", { name: /Quick group/ }));
    expect(await screen.findByRole("listbox", { name: "Agents" })).toBeTruthy();
  });
});
