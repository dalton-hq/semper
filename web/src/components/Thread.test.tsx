import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { BotSchema, MessageRole, MessageSchema } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { CONNECT_ASK, RESEARCH_ITEM } from "../test/asks";
import { today } from "../test/build";
import { LAUNCH, withGroupChats } from "../test/chats";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

function renderAt(path: string, data: SemperData = demoData(now), sendHoldMs?: number) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return render(<App data={data} since={since} now={now} history={history} demo sendHoldMs={sendHoldMs} />);
}

function runs(): HTMLElement[] {
  return Array.from(document.querySelectorAll<HTMLElement>("section.run"));
}

describe("Thread", () => {
  it("retries just the unread messages and keeps the other runs", async () => {
    const demo = demoData(now);
    let fail = true;
    let otherReads = 0;
    renderAt("/agent/claude:demo-blog", {
      ...demo,
      async getRun(req, opts) {
        if (req.runId === "demo-blog-2" && fail) throw new Error("offline");
        if (req.runId === "demo-blog-1") otherReads++;
        return demo.getRun(req, opts);
      },
    });
    const alert = await screen.findByRole("alert", {}, { timeout: 3000 });
    expect(alert.textContent).toContain("Semper could not load these messages.");
    expect(screen.getByText("Scheduled the post.")).toBeTruthy();
    expect(screen.queryByText("Reading the messages.")).toBeNull();
    fail = false;
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("Opened the pull request.")).toBeTruthy();
    expect(otherReads).toBe(1);
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("keeps the newest page on a deep link and waits for Retry after older runs fail", async () => {
    const demo = demoData(now);
    let fail = true;
    let olderReads = 0;
    renderAt("/run/demo-triage-1", {
      ...demo,
      async listRuns(req, opts) {
        if (req.beforeRunId) {
          olderReads++;
          if (fail) throw new Error("offline");
        }
        return demo.listRuns(req, opts);
      },
    });
    const alert = await screen.findByRole("alert", {}, { timeout: 3000 });
    expect(alert.textContent).toContain("Semper could not load older runs.");
    expect(runs()).toHaveLength(10);
    expect(olderReads).toBe(2); // One request and the query client's single retry.
    fail = false;
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(document.getElementById("run-demo-triage-1")?.hasAttribute("data-focused")).toBe(true));
    expect(runs()).toHaveLength(15);
    expect(olderReads).toBe(3);
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it.each(["/agent/claude:demo-blog", "/run/demo-blog-2"])("offers Retry if the first read fails at %s", async (path) => {
    const demo = demoData(now);
    let fail = true;
    renderAt(path, {
      ...demo,
      async getRun(req, opts) {
        if (fail) throw new Error("offline");
        return demo.getRun(req, opts);
      },
      async listRuns(req, opts) {
        if (fail) throw new Error("offline");
        return demo.listRuns(req, opts);
      },
    });
    const alert = await screen.findByRole("alert", {}, { timeout: 3000 });
    fail = false;
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("Opened the pull request.")).toBeTruthy();
  });

  it("still explains when a linked run is missing", async () => {
    renderAt("/run/missing");
    expect(await screen.findByText(/Semper does not know this run/, {}, { timeout: 3000 })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
  });

  it("shows the agent's header, its runs oldest first, and the ask inline", async () => {
    renderAt("/agent/claude-duet:standup");
    expect(await screen.findByRole("heading", { level: 1, name: "standup" })).toBeTruthy();
    expect(screen.getByText("2 things need you")).toBeTruthy();
    expect(await screen.findByText("Notes are drafted. Posting to #team.", { selector: ".reported-text" })).toBeTruthy();
    // In the flow, a compact record of the ask.
    const record = document.getElementById("ask-demo-standup-1-e3")!;
    expect(within(record).getByText("Needs you: Choose an answer")).toBeTruthy();
    // Over the composer, the ask docked: this approval waits in Duet, so it says so,
    // with the link that opens Duet.
    const dock = screen.getByRole("region", { name: "standup asks" });
    expect(within(dock).getByText("May I post the team notes in #team?")).toBeTruthy();
    expect(within(dock).queryByRole("group", { name: "Answers" })).toBeNull();
    expect(within(dock).getByText("This waits for you in Claude Duet. Approve it there: Semper cannot.")).toBeTruthy();
    expect(within(dock).getByRole("link", { name: "Open in Duet" }).getAttribute("href")).toMatch(/^https:\/\/claude\.ai\//);
    // Its own word, and whose: Semper does not read the platform (DECISIONS 175, 202).
    expect(screen.getAllByText("The agent reported this itself. Semper does not read Claude Duet.").length).toBeGreaterThan(0);
    // The missed deadline sits in the thread where it fell.
    // Today's miss and one 8 days ago: standup has no older runs, so both have their place.
    expect(screen.getAllByText(/Missed a deadline: Team notes in Slack/)).toHaveLength(2);
  });

  it("names the service an ask is about, in its record", async () => {
    renderAt("/agent/hermes:demo-research", demoData(now, { everyAsk: true, asks: { [RESEARCH_ITEM]: CONNECT_ASK } }));
    const record = await waitFor(() => {
      const r = document.getElementById("ask-demo-research-3-e2");
      expect(r).toBeTruthy();
      return r!;
    });
    expect(record.querySelector(".tool-chip")?.textContent).toBe("Slack");
  });

  it("says at the end of the thread that the agent is working while it runs a turn, and not when it is idle", async () => {
    renderAt("/agent/claude:demo-inbox");
    const row = await screen.findByRole("status", { name: "inbox is working" });
    expect(row.textContent).toMatch(/inbox is working/);
    expect(row.textContent).toMatch(/last update/);
    expect(row.querySelector(".light-shape")).toBeTruthy();
  });

  it("shows no working row for an agent that is not running", async () => {
    renderAt("/agent/hermes:demo-muninn");
    await screen.findByRole("heading", { level: 1, name: "muninn" });
    expect(screen.queryByRole("status", { name: /is working/ })).toBeNull();
  });

  it("starts each run with a divider: who started it, its state, and its report or an honest inferred", async () => {
    renderAt("/agent/claude:demo-blog");
    await screen.findByText("Opened the pull request.");
    const [first, second] = runs();
    expect(within(first!).getByText("Routine or event")).toBeTruthy();
    expect(within(first!).getByText("Scheduled the OOMKilled post for 10:00")).toBeTruthy();
    expect(within(second!).getByText("You")).toBeTruthy();
    expect(within(second!).getByText("reported back")).toBeTruthy();
    // Your message is a bubble; what the run made is a link, with the service's icon.
    expect(within(second!).getByText("Write up the OOMKilled triage notes as a post.").className).toContain("bubble");
    const pr = within(second!).getByRole("link", { name: /OOMKilled triage/ });
    expect(pr.getAttribute("href")).toBe("https://github.com/example/site/pull/142");
    expect(pr.querySelector('.tool-icon[data-tool="github"]')).toBeTruthy();
  });

  it("folds what a scheduled job was asked: nobody typed it, so it is no bubble of yours", async () => {
    const demo = demoData(now);
    const data: SemperData = {
      ...demo,
      async getRun(req, opts) {
        const res = await demo.getRun(req, opts);
        res.messages = res.messages.map((m) => create(MessageSchema, { ...m, via: m.role === MessageRole.USER || m.role === MessageRole.BOT ? "cron" : "" }));
        return res;
      },
    };
    renderAt("/agent/claude:demo-blog", data);
    await screen.findByText("Opened the pull request.");
    const second = runs()[1]!;
    const fold = within(second).getByText("What the job was asked").closest("details") as HTMLDetailsElement;
    expect(fold.open).toBe(false);
    expect(within(fold).getByText("Write up the OOMKilled triage notes as a post.")).toBeTruthy();
    expect(second.querySelector(".bubble")).toBeNull();
  });

  it("says where a message came from, once per surface, quietly", async () => {
    const demo = demoData(now);
    const data: SemperData = {
      ...demo,
      async getRun(req, opts) {
        const res = await demo.getRun(req, opts);
        res.messages = res.messages.map((m) => create(MessageSchema, { ...m, via: m.role === MessageRole.USER || m.role === MessageRole.BOT ? "telegram" : "" }));
        return res;
      },
    };
    renderAt("/agent/claude:demo-blog", data);
    await screen.findByText("Opened the pull request.");
    const second = runs()[1]!;
    const labels = within(second).getAllByText("via Telegram");
    expect(labels).toHaveLength(1);
    expect(labels[0]!.className).toBe("msg-via");
    // The label sits with the message it belongs to: the person's bubble.
    expect(labels[0]!.closest(".msg-user")).toBeTruthy();
  });

  it("names who wrote each reply in a group chat, linked to that agent when Semper lists it (DECISIONS 124)", async () => {
    const demo = demoData(now);
    const data: SemperData = {
      ...demo,
      async getRun(req, opts) {
        const res = await demo.getRun(req, opts);
        res.messages = res.messages.map((m) =>
          m.role === MessageRole.BOT ? create(MessageSchema, { ...m, author: "social", authorBotKey: "hermes:demo-social" }) : m,
        );
        return res;
      },
    };
    renderAt("/agent/claude:demo-blog", data);
    await screen.findByText("Opened the pull request.");
    const second = runs()[1]!;
    const names = within(second).getAllByText("social", { selector: ".msg-author, .msg-author *" });
    expect(names.length).toBeGreaterThan(0);
    expect(names[0]!.closest("a")?.getAttribute("href")).toBe("/agent/hermes%3Ademo-social");
    // The person's own bubble names no author.
    expect(within(second).getByText("Write up the OOMKilled triage notes as a post.").closest(".msg-user")?.querySelector(".msg-author")).toBeNull();
  });

  it("shows a message from another agent as that agent talking, never as your bubble (DECISIONS 192)", async () => {
    const demo = demoData(now);
    const data: SemperData = {
      ...demo,
      async getRun(req, opts) {
        const res = await demo.getRun(req, opts);
        res.messages = res.messages.map((m) =>
          m.role === MessageRole.USER && m.text === "Write up the OOMKilled triage notes as a post."
            ? create(MessageSchema, { ...m, author: "Social Chief", authorBotKey: "hermes:demo-social", text: "Social: the **post** is drafted." })
            : m,
        );
        return res;
      },
    };
    renderAt("/agent/claude:demo-blog", data);
    const words = await screen.findByText("post");
    const msg = words.closest(".msg")!;
    expect(msg.classList.contains("msg-user")).toBe(false);
    expect(msg.classList.contains("msg-peer")).toBe(true);
    // Who wrote it, linked to that agent, and who it went to.
    const line = msg.querySelector(".msg-author") as HTMLElement;
    expect(within(line).getByRole("link", { name: "social" }).getAttribute("href")).toBe("/agent/hermes%3Ademo-social");
    expect(within(line).getByText("to blog")).toBeTruthy();
    // An agent's words are read as markdown, like any agent reply.
    expect(words.tagName).toBe("STRONG");
    // Its message has the actions any agent's has (DECISIONS 194).
    const group = within(msg as HTMLElement).getByRole("group", { name: "Message actions" });
    expect(within(group).getByRole("button", { name: "Reply" })).toBeTruthy();
    expect(within(group).getByRole("button", { name: "More" })).toBeTruthy();
  });

  it("names the agent as Semper lists it now, and the name it wrote under when renamed since (DECISIONS 146)", async () => {
    const demo = demoData(now);
    const data: SemperData = {
      ...demo,
      async getRun(req, opts) {
        const res = await demo.getRun(req, opts);
        res.messages = res.messages.map((m) =>
          m.role === MessageRole.BOT ? create(MessageSchema, { ...m, author: "scout", authorBotKey: "hermes:demo-social" }) : m,
        );
        return res;
      },
    };
    renderAt("/agent/claude:demo-blog", data);
    await screen.findByText("Opened the pull request.");
    const line = runs()[1]!.querySelector(".msg-author")!;
    expect(within(line as HTMLElement).getByRole("link", { name: "social" })).toBeTruthy();
    expect(within(line as HTMLElement).getByText("as scout")).toBeTruthy();
  });

  it("a group chat: each member's reply named, with its mark, once per turn (DECISIONS 124)", async () => {
    renderAt(`/agent/${LAUNCH}`, withGroupChats(demoData(now, { everyAsk: true }), now));
    await waitFor(() => expect(Array.from(document.querySelectorAll(".msg-author")).map((n) => n.textContent)).toEqual(["blog", "social"]));
    // Each member's name comes with its maker's logo, once per turn: blog's second reply in a row is not named again (DECISIONS 146).
    const marks = Array.from(document.querySelectorAll(".msg-author .agent-mark .logo")).map((n) => n.getAttribute("data-platform"));
    expect(marks).toEqual(["claude", "hermesagent"]);
    expect(document.querySelectorAll(".msg-bot")).toHaveLength(3);
    expect(document.querySelector(".msg-bot[data-turn='more']")).toBeTruthy();
    expect(screen.getByRole("textbox", { name: /launch/ })).toBeTruthy();
  });

  it("says a group chat gone from its platform is a group chat, where its composer was", async () => {
    const demo = withGroupChats(demoData(now, { everyAsk: true }), now);
    const data: SemperData = {
      ...demo,
      async getSnapshot(req, opts) {
        const res = await demo.getSnapshot(req, opts);
        res.bots = res.bots.map((b) => (b.botKey === LAUNCH ? create(BotSchema, { ...b, gone: true }) : b));
        return res;
      },
    };
    renderAt(`/agent/${LAUNCH}`, data);
    expect(await screen.findByText("This group chat was removed from Hermes, so it cannot get messages.")).toBeTruthy();
  });

  it("marks a run without a report as inferred: a quiet word beside its time, not a chip of its own", async () => {
    renderAt("/agent/claude:demo-inbox");
    await screen.findByText("A customer asked about the outage. I drafted a reply.", { selector: ".prose p" });
    const open = runs().at(-1)!;
    expect(within(open).getByText("working")).toBeTruthy();
    const word = within(open).getByText("inferred", { exact: false, selector: ".run-inferred" });
    expect(word.closest(".run-line")).toBeTruthy();
    expect(word.className).not.toContain("tag");
    // Screen readers hear why.
    expect(word.textContent).toContain("Semper inferred this run from its messages");
    // No line under the divider holds only the word.
    expect(open.querySelector(".run-summary")).toBeNull();
  });

  it("says what fills an empty thread, in words that fit the agent", async () => {
    // everyAsk: the demo with Claude Desktop's task in it.
    const demo = demoData(now, { everyAsk: true });
    const empty: SemperData = {
      ...demo,
      async listRuns(req, opts) {
        const res = await demo.listRuns(req, opts);
        if (req.botKey === "claude-desktop:demo-daily-review" || req.botKey === "hermes:demo-muninn") {
          res.runs = [];
          res.nextBeforeRunId = "";
        }
        return res;
      },
    };
    const { unmount } = renderAt("/agent/claude-desktop:demo-daily-review", empty);
    expect(await screen.findByRole("heading", { level: 2, name: "No runs yet" })).toBeTruthy();
    // Semper cannot write to a Claude Desktop task, so it never offers a message.
    expect(screen.getByText("Its runs show up here once Claude Desktop starts it.")).toBeTruthy();
    expect(screen.queryByText(/a message to start one/)).toBeNull();
    unmount();
    renderAt("/agent/hermes:demo-muninn", empty);
    expect(await screen.findByRole("heading", { level: 2, name: "No runs yet" })).toBeTruthy();
    expect(screen.getByText("Send muninn a message to start one. Its scheduled runs show up here too.")).toBeTruthy();
  });

  it("renders the agent's markdown, never its raw HTML", async () => {
    renderAt("/agent/hermes:demo-research");
    const items = await screen.findAllByText("Three", { selector: "strong" });
    expect(items[0]!.closest("li")).toBeTruthy();
  });

  it("shows what a run made once, as a card with its kind and host, not again as a bare link above it", async () => {
    renderAt("/agent/hermes:demo-research");
    await screen.findAllByText("Three", { selector: "strong" });
    const run = runs().at(-1)!;
    // The message's last paragraph was only the brief's link: the card stands for it.
    expect(run.querySelectorAll('.prose a[href="https://docs.example.com/brief"]')).toHaveLength(0);
    const made = within(run).getByRole("list", { name: "What it made" });
    const card = within(made).getByRole("link", { name: /Weekly reliability tooling brief/ });
    expect(card.getAttribute("href")).toBe("https://docs.example.com/brief");
    expect(within(card).getByText("Doc on docs.example.com")).toBeTruthy();
  });

  it("shows a link found in a run without a report once: in the text, with its host, not again as a card", async () => {
    renderAt("/agent/hermes:demo-muninn");
    const run = await waitFor(() => {
      const el = document.getElementById("run-demo-muninn-8");
      expect(el?.querySelector(".prose a")).toBeTruthy();
      return el!;
    });
    const links = Array.from(run.querySelectorAll<HTMLAnchorElement>(".prose a")).map((a) => a.getAttribute("href"));
    expect(links).toEqual([
      "https://github.com/example/site/issues/212",
      "https://linear.app/example/issue/SEM-41",
      "https://github.com/example/site/issues/198",
    ]);
    expect(within(run).queryByRole("list", { name: "What it made" })).toBeNull();
  });

  it("shows a briefing's linked emails once, in its text, never again as cards named by a link's words", async () => {
    renderAt("/run/demo-inbox-0b");
    const run = await waitFor(() => {
      const el = document.getElementById("run-demo-inbox-0b");
      expect(el?.querySelector(".prose a")).toBeTruthy();
      return el!;
    });
    expect(run.querySelectorAll('.prose a[href^="https://mail.google.com/"]')).toHaveLength(4);
    expect(within(run).getByRole("link", { name: /whether Thursday 14:00 works/ })).toBeTruthy();
    expect(within(run).queryByRole("list", { name: "What it made" })).toBeNull();
  });

  it("folds what a run made on one site into one card: the tool once, a row each, the rest behind Show more", async () => {
    renderAt("/run/demo-muninn-7");
    const made = await screen.findByRole("list", { name: "What it made" });
    const github = within(made).getByRole("list", { name: "GitHub, 8 issues on github.com" });
    const group = github.closest("li")!;
    expect(within(group).getByText("GitHub")).toBeTruthy();
    expect(within(group).getByText("8 issues on github.com")).toBeTruthy();
    // Five rows, then the rest on a click: never a fold for one row.
    expect(within(github).getAllByRole("link").map((a) => a.textContent)).toEqual([
      "Build fails on Node 24",
      "Dark mode loses the focus ring",
      "RSS feed drops the last post",
      "Search ignores accents",
      "Footer links open twice",
    ]);
    const more = within(group).getByRole("button", { name: "Show 3 more" });
    expect(more.getAttribute("aria-expanded")).toBe("false");
    fireEvent.click(more);
    expect(within(github).getAllByRole("link")).toHaveLength(8);
    expect(within(github).getByRole("link", { name: "Old post URLs return 404" }).getAttribute("href")).toBe("https://github.com/example/site/issues/213");
    fireEvent.click(within(group).getByRole("button", { name: "Show fewer" }));
    expect(within(github).getAllByRole("link")).toHaveLength(5);
    // One on a site of its own stays a card of its own.
    const linear = within(made).getByRole("link", { name: /Retry the gateway once on a 502/ });
    expect(within(linear).getByText("Issue on linear.app")).toBeTruthy();
  });

  it("calls the links it found in its messages what they are, never what it made", async () => {
    const demo = demoData(now);
    const data: SemperData = {
      ...demo,
      async getRun(req, opts) {
        const got = await demo.getRun(req, opts);
        if (got.run?.id === "demo-muninn-8") got.messages = got.messages.slice(0, 1);
        return got;
      },
    };
    renderAt("/run/demo-muninn-8", data);
    const found = await screen.findByRole("list", { name: "Links in its messages" });
    const run = document.getElementById("run-demo-muninn-8")!;
    expect(run.contains(found)).toBe(true);
    expect(within(found).getByRole("list", { name: "GitHub, 2 links on github.com" })).toBeTruthy();
    expect(within(run).queryByRole("list", { name: "What it made" })).toBeNull();
  });

  it("keeps system entries as quiet lines that expand", async () => {
    const demo = demoData(now);
    const data: SemperData = {
      ...demo,
      async getRun(req, opts) {
        const got = await demo.getRun(req, opts);
        if (got.run?.id === "demo-blog-2") {
          got.messages.push(create(MessageSchema, { entryId: "sys", runId: "demo-blog-2", role: MessageRole.SYSTEM, text: "Routine edited\nNew schedule: 10:00" }));
        }
        return got;
      },
    };
    renderAt("/agent/claude:demo-blog", data);
    const line = await screen.findByText("Note: Routine edited");
    const details = line.closest("details")!;
    expect(details.open).toBe(false);
    fireEvent.click(line);
    expect(within(details).getByText(/New schedule: 10:00/)).toBeTruthy();
  });

  it("loads older runs a page at a time", async () => {
    renderAt("/agent/claude:demo-triage");
    await screen.findByRole("button", { name: "Load older runs" });
    await waitFor(() => expect(runs()).toHaveLength(10));
    fireEvent.click(screen.getByRole("button", { name: "Load older runs" }));
    await waitFor(() => expect(runs()).toHaveLength(15));
    expect(screen.getByText("The start of what Semper has from triage.")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Load older runs" })).toBeNull();
  });

  it("opens the thread at a run from the deep link, paging back to find it", async () => {
    renderAt("/run/demo-triage-1");
    expect(await screen.findByRole("heading", { level: 1, name: "triage" })).toBeTruthy();
    await waitFor(() => expect(document.getElementById("run-demo-triage-1")?.hasAttribute("data-focused")).toBe(true));
  });

  it("offers a reply on a question the agent left", async () => {
    renderAt("/agent/hermes:demo-muninn");
    expect(await screen.findByText("Needs you: it asks")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Reply" }));
    expect(document.activeElement?.id).toBe("composer-input");
  });

});
