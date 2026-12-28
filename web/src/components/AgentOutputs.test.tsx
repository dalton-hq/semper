import { describe, expect, it } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

async function outputsOf(botKey: string) {
  const history = createMemoryHistory({ initialEntries: [`/agent/${botKey}`] });
  render(<App data={demoData(now)} since={since} now={now} history={history} demo />);
  fireEvent.click(await screen.findByRole("button", { name: "Details" }));
  const panel = screen.getByRole("complementary", { name: /details$/ });
  return { history, section: within(panel).getByRole("region", { name: "Outputs" }) };
}

function titles(list: HTMLElement): string[] {
  return within(list)
    .getAllByRole("listitem")
    .map((li) => li.querySelector(".output-title")?.textContent ?? "");
}

describe("Outputs in Details (DECISIONS 152)", () => {
  it("lists what the agent made apart from what it only linked, each newest first, with its tool and its line", async () => {
    const { section } = await outputsOf("hermes:demo-social");
    const made = await within(section).findByRole("list", { name: "Made" });
    expect(titles(made)).toEqual(["Tempo 2.6's TraceQL metrics cut our triage time in half. Notes from a week of use"]);
    expect(within(made).getByText("Post drafted for X")).toBeTruthy();
    const linked = within(section).getByRole("list", { name: "Linked" });
    expect(titles(linked)).toEqual(["a post on on-call load", "Grafana's Tempo 2.6 thread", "the replies doc", "launch post"]);
    expect(within(section).getByText("Links in its messages. It may only have pointed to them.")).toBeTruthy();
    expect(within(linked).getAllByText("Our launch post has 41 comments. Three ask about pricing; the answers are in the replies doc.")).toHaveLength(2);
    // Opening is the person's click, in the browser, never with Semper's window.
    const open = within(linked).getByRole("link", { name: "a post on on-call load" });
    expect(open.getAttribute("href")).toBe("https://www.linkedin.com/posts/example_oncall-activity-7262000000000000001");
    expect(open.getAttribute("target")).toBe("_blank");
    expect(open.getAttribute("rel")).toBe("noopener noreferrer");
  });

  it("filters by tool and finds words in titles and lines", async () => {
    const { section } = await outputsOf("hermes:demo-social");
    const filter = await within(section).findByRole("group", { name: "Filter by tool" });
    fireEvent.click(within(filter).getByRole("button", { name: "LinkedIn, 2" }));
    await waitFor(() => expect(titles(within(section).getByRole("list", { name: "Linked" }))).toEqual(["a post on on-call load", "launch post"]));
    expect(within(section).queryByRole("list", { name: "Made" })).toBeNull();
    fireEvent.click(within(filter).getByRole("button", { name: "All" }));
    fireEvent.change(within(section).getByRole("searchbox", { name: "Search social's outputs" }), { target: { value: "pricing" } });
    await waitFor(() => expect(titles(within(section).getByRole("list", { name: "Linked" }))).toEqual(["the replies doc", "launch post"]));
    fireEvent.change(within(section).getByRole("searchbox", { name: "Search social's outputs" }), { target: { value: "kubernetes" } });
    expect(await within(section).findByText("Nothing matches.")).toBeTruthy();
  });

  it("folds the same link in several runs into one, and leads to the run it came from", async () => {
    const { section, history } = await outputsOf("claude:demo-inbox");
    const linked = await within(section).findByRole("list", { name: "Linked" });
    const row = within(linked).getByRole("link", { name: "whether Thursday 14:00 works" }).closest("li")!;
    expect(within(row).getByText("mail.google.com, in 2 runs")).toBeTruthy();
    fireEvent.click(within(row).getByRole("link", { name: /^Go to the run, / }));
    await waitFor(() => expect(history.location.pathname).toBe("/run/demo-inbox-0b"));
  });

  it("says so in one line when an agent has made and linked nothing", async () => {
    const { section } = await outputsOf("claude:demo-triage");
    expect(await within(section).findByText("Nothing yet. What it makes and links in its runs shows here.")).toBeTruthy();
    expect(within(section).queryByRole("searchbox")).toBeNull();
  });
});
