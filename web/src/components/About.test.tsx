import { describe, expect, it } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { today } from "../test/build";
import { LAUNCH, withGroupChats } from "../test/chats";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

async function openDetails(botKey = "claude:demo-blog", data = demoData(now)) {
  const history = createMemoryHistory({ initialEntries: [`/agent/${botKey}`] });
  render(<App data={data} since={since} now={now} history={history} demo />);
  fireEvent.click(await screen.findByRole("button", { name: "Details" }));
  return { history, panel: screen.getByRole("complementary", { name: /details$/ }) };
}

function facts(panel: HTMLElement): Record<string, string> {
  const list = within(panel).getByRole("list", { name: "Facts" });
  const out: Record<string, string> = {};
  for (const row of within(list).getAllByRole("listitem")) {
    const term = row.querySelector(".fact-term")?.textContent ?? "";
    out[term] = row.querySelector(".fact-value")?.textContent ?? "";
  }
  return out;
}

describe("Details panel", () => {
  it("names the agent and the app it runs in, then says what it does", async () => {
    const { panel } = await openDetails();
    expect(panel.getAttribute("aria-label")).toBe("blog details");
    expect(within(panel).getByRole("heading", { level: 2, name: "blog" })).toBeTruthy();
    expect(within(panel).getByText("Claude agent")).toBeTruthy();
    expect(within(panel).getByText("Drafts posts and opens pull requests on the site.")).toBeTruthy();
  });

  it("calls a group chat one, and lists its members with their marks and lights (DECISIONS 146)", async () => {
    const { panel } = await openDetails(LAUNCH, withGroupChats(demoData(now, { everyAsk: true }), now));
    expect(within(panel).getByText("Hermes group chat")).toBeTruthy();
    expect(within(panel).queryByText(/does not share an agent's instructions/)).toBeNull();
    const members = within(panel).getByRole("list", { name: "Members" });
    const rows = within(members).getAllByRole("listitem");
    expect(rows.map((r) => r.querySelector(".about-member-name")?.textContent)).toEqual(["blog", "social"]);
    expect(within(rows[0]!).getByRole("link", { name: "blog" }).getAttribute("href")).toBe("/agent/claude%3Ademo-blog");
    expect(rows[0]!.querySelector(".agent-mark")).toBeTruthy();
    expect(rows[0]!.querySelector(".light-shape")).toBeTruthy();
    expect(within(rows[1]!).getByText(/needs? you/)).toBeTruthy();
  });

  it("lists the facts that matter at a glance", async () => {
    const { panel } = await openDetails();
    const f = facts(panel);
    expect(Object.keys(f)).toEqual(["State", "Last ran", "Reports back", "Needs you"]);
    expect(f["State"]).toBe("idle");
    expect(f["Reports back"]).toBe("2 of its last 2 runs");
    expect(f["Needs you"]).toBe("Nothing");
  });

  it("draws each deadline's recent record as lights, with the count in words", async () => {
    const { panel } = await openDetails();
    const deadline = within(panel).getByRole("group", { name: "Daily post drafted" });
    expect(within(deadline).getByText("19 of 20 on time")).toBeTruthy();
    const record = within(deadline).getByRole("img", { name: "Last 20 deadlines: 19 on time, 1 missed" });
    expect(record.querySelectorAll(".light-shape")).toHaveLength(20);
    expect(record.querySelectorAll('.light-shape[data-state="missed"]')).toHaveLength(1);
    expect(within(deadline).getByText(/^Next due /)).toBeTruthy();
  });

  it("links its recent runs, newest first, to their place in the thread", async () => {
    const { panel } = await openDetails();
    const runs = within(panel).getByRole("list", { name: "Recent runs" });
    const links = within(runs).getAllByRole("link");
    expect(links.length).toBeGreaterThan(0);
    expect(links.length).toBeLessThanOrEqual(5);
    expect(links[0]!.textContent).toMatch(/Drafted a post on OOMKilled triage/);
    expect(links[0]!.getAttribute("href")).toMatch(/^\/run\//);
  });

  it("keeps Open in its app, and closes", async () => {
    const { panel } = await openDetails("claude-duet:standup");
    expect(within(panel).getByRole("link", { name: "Open in Duet" })).toBeTruthy();
    fireEvent.click(within(panel).getByRole("button", { name: "Close details" }));
    expect(screen.queryByRole("complementary", { name: /details$/ })).toBeNull();
  });
});

describe("Deadlines in the Details panel", () => {
  it("adds a deadline: the id follows the name, the next 5 due times show before saving, then it is a card", async () => {
    const { panel } = await openDetails("hermes:demo-muninn");
    expect(within(panel).getByText("No deadlines yet.")).toBeTruthy();
    fireEvent.click(within(panel).getByRole("button", { name: "Add a deadline" }));
    const form = within(panel).getByRole("form", { name: "Add a deadline" });
    fireEvent.change(within(form).getByLabelText("Name"), { target: { value: "Issues triaged" } });
    expect((within(form).getByLabelText("Id") as HTMLInputElement).value).toBe("issues-triaged");
    fireEvent.change(within(form).getByLabelText("Due"), { target: { value: "weekdays" } });
    fireEvent.change(within(form).getByLabelText("Time"), { target: { value: "08:30" } });
    // The preview follows the schedule; the last answer stays while the next one loads.
    expect(await within(form).findByText("Every weekday by 08:30")).toBeTruthy();
    const preview = within(form).getByRole("list", { name: "Next 5 due times" });
    expect(within(preview).getAllByRole("listitem")).toHaveLength(5);
    expect(within(form).getByText(/Its report must name it: issues-triaged/)).toBeTruthy();

    fireEvent.click(within(form).getByRole("button", { name: "Save" }));
    const card = await within(panel).findByRole("group", { name: "Issues triaged" });
    expect(within(card).getByText("Not decided yet")).toBeTruthy();
    expect(within(card).getByText("Every weekday by 08:30")).toBeTruthy();
    expect(within(panel).queryByRole("form")).toBeNull();
  });

  it("says why a schedule cannot work, and keeps Save off", async () => {
    const { panel } = await openDetails("hermes:demo-muninn");
    fireEvent.click(within(panel).getByRole("button", { name: "Add a deadline" }));
    const form = within(panel).getByRole("form", { name: "Add a deadline" });
    fireEvent.change(within(form).getByLabelText("Name"), { target: { value: "Odd one" } });
    fireEvent.change(within(form).getByLabelText("Due"), { target: { value: "cron" } });
    fireEvent.change(within(form).getByLabelText("Cron"), { target: { value: "0 25 * * *" } });
    expect(await within(form).findByText('The hour "25" is out of range: use 0 to 23.')).toBeTruthy();
    expect((within(form).getByRole("button", { name: "Save" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("shows the daemon's refusal in its own words and keeps the form", async () => {
    const { panel } = await openDetails("hermes:demo-muninn");
    fireEvent.click(within(panel).getByRole("button", { name: "Add a deadline" }));
    const form = within(panel).getByRole("form", { name: "Add a deadline" });
    fireEvent.change(within(form).getByLabelText("Name"), { target: { value: "Blog daily" } });
    await within(form).findByRole("list", { name: "Next 5 due times" });
    fireEvent.click(within(form).getByRole("button", { name: "Save" }));
    expect(await within(form).findByRole("alert")).toBeTruthy();
    expect(within(form).getByRole("alert").textContent).toBe("A deadline with the id blog-daily exists already: pick another id.");
  });

  it("edits a deadline: the form starts from it and the id stays", async () => {
    const { panel } = await openDetails();
    const card = within(panel).getByRole("group", { name: "Daily post drafted" });
    fireEvent.click(within(card).getByRole("button", { name: "Edit" }));
    const form = within(panel).getByRole("form", { name: "Edit Daily post drafted" });
    expect((within(form).getByLabelText("Id") as HTMLInputElement).disabled).toBe(true);
    expect((within(form).getByLabelText("Due") as HTMLSelectElement).value).toBe("daily");
    fireEvent.change(within(form).getByLabelText("Name"), { target: { value: "Post drafted" } });
    await within(form).findByRole("list", { name: "Next 5 due times" });
    fireEvent.click(within(form).getByRole("button", { name: "Save" }));
    const edited = await within(panel).findByRole("group", { name: "Post drafted" });
    // The record stays.
    expect(within(edited).getByText("19 of 20 on time")).toBeTruthy();
  });

  it("deletes a deadline after asking once", async () => {
    const { panel } = await openDetails();
    const card = within(panel).getByRole("group", { name: "Daily post drafted" });
    fireEvent.click(within(card).getByRole("button", { name: "Delete" }));
    expect(within(card).getByText("Delete Daily post drafted and its record?")).toBeTruthy();
    fireEvent.click(within(card).getByRole("button", { name: "Keep it" }));
    expect(within(card).queryByText(/and its record/)).toBeNull();
    fireEvent.click(within(card).getByRole("button", { name: "Delete" }));
    fireEvent.click(within(card).getByRole("button", { name: "Delete it" }));
    await waitFor(() => expect(within(panel).queryByRole("group", { name: "Daily post drafted" })).toBeNull());
    expect(within(panel).getByText("No deadlines yet.")).toBeTruthy();
  });
});
