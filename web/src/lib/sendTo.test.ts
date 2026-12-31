import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";
import {
  ArtifactSchema,
  AskSchema,
  DetailSchema,
  HandedOffSchema,
  HandoffKind,
  HandoffSchema,
  InterruptSchema,
  MessageRole,
  MessageSchema,
  OutputSchema,
  ReceiptSchema,
  RunSchema,
  RunState,
  RunTrigger,
  SendState,
  type Handoff,
} from "../gen/semper/v1/semper_pb";
import { withCitations, type Citation } from "./citations";
import { askSource, backTo, forwardCitations, fromLine, handedOffBy, handoffsOf, messageSource, outputSource, runSource, sentToWords, sourceCitation, sourceKey, type SendSource } from "./sendTo";

const now = new Date(2026, 11, 13, 9, 30);
const at = new Date(2026, 11, 13, 2, 14);

const msg: SendSource = {
  kind: "message",
  botKey: "hermes:research",
  botName: "research",
  provider: "hermes",
  runId: "run_1",
  entryId: "e1",
  at,
  text: "The build is red since 02:00.\n\nI think the cache is stale.",
};

describe("fromLine", () => {
  it("names the agent, its provider and when, in the person's words", () => {
    expect(fromLine("research", "hermes", at, now)).toBe("From research in Hermes, 02:14");
    expect(fromLine("research", "hermes", new Date(2026, 11, 12, 18, 4), now)).toBe("From research in Hermes, 18:04 yesterday");
  });

  it("says no time when it does not know one", () => {
    expect(fromLine("triage", "claude", undefined, now)).toBe("From triage in Claude");
  });
});

describe("sourceCitation", () => {
  it("is a citation of the whole source, with where it came from", () => {
    const c = sourceCitation(msg, now);
    expect(c.text).toBe(msg.text);
    expect(c.source).toBe("m:e1");
    expect(c.runId).toBe("run_1");
    expect(c.comment).toBe("");
    expect(c.from).toEqual({ botKey: "hermes:research", line: "From research in Hermes, 02:14", kind: "message", runId: "run_1", entryId: "e1", at: at.getTime() });
  });

  it("goes as a quote under the line that says where it came from", () => {
    const c = sourceCitation(msg, now);
    expect(withCitations([c], "Can you look?")).toBe(
      "From research in Hermes, 02:14:\n> The build is red since 02:00.\n>\n> I think the cache is stale.\n\nCan you look?",
    );
  });

  it("names the member of a group chat who wrote the words, not the group", () => {
    const c = sourceCitation({ ...msg, author: "frank" }, now);
    expect(c.from?.line).toBe("From frank in Hermes, 02:14");
  });

  it("keeps one id per source, so the same source twice is one chip", () => {
    expect(sourceCitation(msg, now).id).toBe(sourceCitation({ ...msg, text: "other" }, now).id);
    const run = sourceCitation({ ...msg, kind: "run", entryId: undefined }, now);
    const output = sourceCitation({ ...msg, kind: "output", entryId: undefined, url: "https://github.com/acme/site/pull/7" }, now);
    expect(new Set([sourceCitation(msg, now).id, run.id, output.id]).size).toBe(3);
    expect(run.source).toBe("r:run_1");
  });
});

describe("handoffsOf", () => {
  it("is where each handed-over quote came from, for the daemon's record", () => {
    const plain: Citation = { id: "m:e9@0-3", source: "m:e9", runId: "run_9", text: "abc", comment: "", start: 0, end: 3 };
    const output = sourceCitation({ ...msg, kind: "output", entryId: undefined, url: "https://x.com/a/status/1", at: undefined }, now);
    const got = handoffsOf([plain, sourceCitation(msg, now), output]);
    expect(got).toHaveLength(2);
    expect(got[0]).toEqual(
      create(HandoffSchema, { botKey: "hermes:research", runId: "run_1", entryId: "e1", kind: HandoffKind.MESSAGE, at: timestampFromDate(at) }),
    );
    expect(got[1]!.kind).toBe(HandoffKind.OUTPUT);
    expect(got[1]!.url).toBe("https://x.com/a/status/1");
    expect(got[1]!.at).toBeUndefined();
  });
});

describe("handedOffBy and sentToWords", () => {
  const h = (to: string, from: { kind: HandoffKind; entryId?: string; url?: string }, state = SendState.ACCEPTED) =>
    create(HandedOffSchema, { toBotKey: to, state, from: create(HandoffSchema, { botKey: "hermes:research", runId: "run_1", ...from }) });

  it("groups what a run handed over by the place it came from, each agent once", () => {
    const list = [
      h("hermes:triage", { kind: HandoffKind.MESSAGE, entryId: "e1" }),
      h("hermes:blog", { kind: HandoffKind.MESSAGE, entryId: "e1" }),
      h("hermes:triage", { kind: HandoffKind.MESSAGE, entryId: "e1" }),
      h("hermes:triage", { kind: HandoffKind.RUN }),
      h("hermes:triage", { kind: HandoffKind.OUTPUT, url: "https://a.dev/x" }),
      h("hermes:gone", { kind: HandoffKind.MESSAGE, entryId: "e1" }, SendState.REJECTED),
    ];
    const by = handedOffBy(list);
    expect(by.get(sourceKey("message", "e1"))?.map((x) => x.toBotKey)).toEqual(["hermes:triage", "hermes:blog"]);
    expect(by.get(sourceKey("run"))?.map((x) => x.toBotKey)).toEqual(["hermes:triage"]);
    expect(by.get(sourceKey("output", "https://a.dev/x"))).toHaveLength(1);
  });

  it("says where it went in plain words", () => {
    expect(sentToWords(["triage"])).toBe("Sent to triage");
    expect(sentToWords(["triage", "blog"])).toBe("Sent to triage and blog");
    expect(sentToWords(["triage", "blog", "muninn"])).toBe("Sent to triage, blog and muninn");
  });
});

describe("backTo (DECISIONS 308)", () => {
  const from = (...keys: string[]) => keys.map((botKey) => create(HandoffSchema, { botKey, runId: "run_a", kind: HandoffKind.MESSAGE }));
  const said = (handoffs: Handoff[], more: MessageInitShape<typeof MessageSchema> = {}) => create(MessageSchema, { entryId: "u1", role: MessageRole.USER, text: "Do it", handoffs, ...more });

  it("names each agent whose words the run worked from, once", () => {
    expect(backTo("hermes:planner", [said(from("grokbot:travel", "grokbot:travel")), said(from("muse:studio"))])).toEqual(["grokbot:travel", "muse:studio"]);
  });

  it("leaves out the agent itself, a message still waiting in Semper, and what an agent said", () => {
    expect(backTo("hermes:planner", [said(from("hermes:planner")), said(from("grokbot:travel"), { held: true }), said(from("grokbot:travel"), { role: MessageRole.BOT })])).toEqual([]);
    expect(backTo("hermes:planner", undefined)).toEqual([]);
  });

  it("leaves out words that are themselves the answer to what this agent sent", () => {
    expect(backTo("grokbot:travel", [said(from("hermes:planner"))], new Set(["run_a"]))).toEqual([]);
    expect(backTo("grokbot:travel", [said(from("hermes:planner"))], new Set(["run_b"]))).toEqual(["hermes:planner"]);
  });
});

describe("sources", () => {
  const bot = { botKey: "hermes:research", name: "research", provider: "hermes" };

  it("hands over a message whole, naming a member who wrote it", () => {
    const m = create(MessageSchema, { entryId: "e1", text: "Done.", at: timestampFromDate(at) });
    expect(messageSource(bot, m, "run_1")).toEqual({ kind: "message", botKey: bot.botKey, botName: "research", provider: "hermes", runId: "run_1", entryId: "e1", at, text: "Done." });
    expect(messageSource(bot, m, "run_1", "frank").author).toBe("frank");
    expect(messageSource(bot, m, "run_1", "research").author).toBeUndefined();
  });

  it("hands over a run as its report, what it asks and what it made", () => {
    const run = create(RunSchema, {
      id: "run_1",
      summary: "Opened the fix.",
      state: RunState.SUCCEEDED,
      openedAt: timestampFromDate(at),
      closedAt: timestampFromDate(new Date(at.getTime() + 60_000)),
      receipt: create(ReceiptSchema, { needs: "A review", artifacts: [create(ArtifactSchema, { url: "https://github.com/a/b/pull/7", title: "Fix the cache" })] }),
    });
    const s = runSource(bot, run);
    expect(s.kind).toBe("run");
    // When the report was written, not when the run began.
    expect(s.at).toEqual(new Date(at.getTime() + 60_000));
    expect(s.text).toBe("Opened the fix.\n\nIt asks: A review\n\nWhat it made:\n- Fix the cache: https://github.com/a/b/pull/7");
    const quiet = runSource(bot, create(RunSchema, { id: "run_2", state: RunState.SETTLED, trigger: RunTrigger.SCHEDULE }));
    expect(quiet.text).toMatch(/^Scheduled run, /);
  });

  it("hands over an output as its title, link and line", () => {
    const o = create(OutputSchema, { url: "https://x.com/a/status/1", title: "The launch post", context: "Posted the launch post", runId: "run_1" });
    expect(outputSource(bot, o)).toMatchObject({ kind: "output", url: o.url, runId: "run_1", text: "The launch post\nhttps://x.com/a/status/1\nPosted the launch post" });
  });

  it("hands over an Inbox item as what it asks and its details", () => {
    const it2 = create(InterruptSchema, {
      id: "int_1",
      runId: "run_1",
      title: "Approve the deploy",
      ask: create(AskSchema, { entryId: "e5", prompt: "Deploy to production?", details: [create(DetailSchema, { key: "Service", value: "api" })] }),
    });
    expect(askSource(bot, it2)).toMatchObject({ kind: "ask", entryId: "e5", interruptId: "int_1", runId: "run_1", text: "Approve the deploy\n\nDeploy to production?\n\nService: api" });
  });

  it("names an approval's details as its card does", () => {
    const it2 = create(InterruptSchema, {
      id: "int_2",
      title: "Send the invoice to Acme",
      ask: create(AskSchema, { kind: "permission", entryId: "apr_1", prompt: "Send the invoice to Acme", details: [create(DetailSchema, { key: "what", value: "To: acme@example.com" })] }),
    });
    expect(askSource(bot, it2).text).toBe("Send the invoice to Acme\n\nWhat exactly: To: acme@example.com");
  });
});

describe("forwardCitations", () => {
  const research = { botKey: "hermes:research", name: "research", provider: "hermes" };
  const now = new Date(2026, 11, 13, 9, 0);
  const cite = (source: string, extra: Partial<Citation> = {}): Citation => ({ id: `${source}@0-4`, source, runId: "run_1", text: "Done", comment: "", start: 0, end: 4, ...extra });

  it("makes this thread's quotes words handed over from its agent", () => {
    const [m, r] = forwardCitations([cite("m:e1"), cite("r:run_1")], undefined, research, now);
    expect(m!.from).toEqual({ botKey: research.botKey, line: "From research in Hermes", kind: "message", runId: "run_1", entryId: "e1" });
    expect(r!.from).toMatchObject({ kind: "run", runId: "run_1" });
    expect(r!.from!.entryId).toBeUndefined();
  });

  it("names a group chat member, and keeps a quote that was handed over already", () => {
    const handed = sourceCitation({ kind: "output", botKey: "hermes:blog", botName: "blog", provider: "hermes", runId: "run_9", url: "https://a.b/c", text: "c" }, now);
    const [member, kept] = forwardCitations([cite("m:e2", { author: "frank" }), handed], undefined, research, now);
    expect(member!.from!.line).toBe("From frank in Hermes");
    expect(kept).toBe(handed);
  });

  it("puts the message replied to first, as a quote of its own", () => {
    const reply = { entryId: "e7", runId: "run_2", text: " Ship it? ", author: "research" };
    const [first] = forwardCitations([], reply, research, now);
    expect(first).toMatchObject({ source: "m:e7", text: "Ship it?", from: { kind: "message", entryId: "e7", runId: "run_2" } });
    const [mine] = forwardCitations([], { ...reply, mine: true, author: "you" }, research, now);
    expect(mine!.from!.line).toBe("From your message to research");
  });
});
