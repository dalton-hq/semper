// The demo's agents on the platforms that report through the Semper connector
// (DECISIONS 304), as the daemon's demo has them (internal/daemon/
// connectordemo.go): planner on Claude Duet, travel on OpenAI dots and studio
// on Meta Muse. All three are made up. Each has a night of runs it reported
// and one question that waits. Nothing leaves the page.
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import {
  AskAction,
  AskSchema,
  BotHealth,
  BotSchema,
  InterruptKind,
  InterruptSchema,
  InterruptState,
  MessageRole,
  MessageSchema,
  ReceiptStatus,
  RunSchema,
  RunSource,
  RunState,
  RunTrigger,
  TimeSource,
  type Ask,
  type Bot,
  type Interrupt,
  type Message,
  type Run,
} from "../gen/semper/v1/semper_pb";
import { providerName } from "../lib/proto";

const M = 60_000;
const H = 60 * M;

interface Reported {
  /** How long ago it checked in, and how long the run took. */
  ago: number;
  took: number;
  title: string;
  summary: string;
  link?: { url: string; title: string };
}

interface ConnectorAgent {
  provider: string;
  name: string;
  night: Reported[];
  askedAgo: number;
  question: string;
  options: string[];
}

const AGENTS: ConnectorAgent[] = [
  {
    provider: "claude-duet",
    name: "planner",
    night: [
      { ago: 26 * H, took: 6 * M, title: "Morning brief", summary: "Your brief is ready: 4 meetings, and a free afternoon." },
      { ago: 9 * H, took: 11 * M, title: "Sort yesterday's notes", summary: "Sorted 9 notes. Three became tasks for this week." },
      {
        ago: 50 * M,
        took: 9 * M,
        title: "Morning brief",
        summary: "Your brief is ready: 5 meetings. Two of them overlap at 15:00.",
        link: { url: "https://docs.example.com/morning-brief", title: "Morning brief" },
      },
    ],
    askedAgo: 38 * M,
    question: "The design review and the call with Dana overlap at 15:00. Which one should I move?",
    options: ["Move the review", "Move the call"],
  },
  {
    provider: "openai-dots",
    name: "travel",
    night: [
      {
        ago: 7 * H,
        took: 25 * M,
        title: "Compare flights to Lisbon",
        summary: "Compared 14 flights to Lisbon. Two fit your calendar.",
        link: { url: "https://docs.example.com/lisbon-flights", title: "Flights to Lisbon" },
      },
    ],
    askedAgo: 2 * H + 5 * M,
    question: "Which flight should I hold for Lisbon?",
    options: ["08:10, direct", "11:45, one stop"],
  },
  {
    provider: "meta-muse",
    name: "studio",
    night: [
      { ago: 5 * H, took: 14 * M, title: "Read last night's comments", summary: "Read 48 comments. Three ask about opening hours." },
      {
        ago: 85 * M,
        took: 12 * M,
        title: "Draft the spring post",
        summary: "The spring post is drafted, with two covers to pick from.",
        link: { url: "https://docs.example.com/spring-post", title: "Spring post, draft" },
      },
    ],
    askedAgo: 71 * M,
    question: "Which cover should the spring post use?",
    options: ["The workshop", "The lake"],
  },
];

/** The three agents: their bots, runs, messages and questions, as the daemon reports them. */
export function connectorAgentsDemo(now: Date): { bots: Bot[]; runs: Run[]; messages: Map<string, Message[]>; interrupts: Interrupt[] } {
  const ago = (ms: number) => timestampFromDate(new Date(now.getTime() - ms));
  const out = { bots: [] as Bot[], runs: [] as Run[], messages: new Map<string, Message[]>(), interrupts: [] as Interrupt[] };
  for (const a of AGENTS) {
    const botKey = `${a.provider}:${a.name}`;
    const events = a.provider === "openai-dots"; // it subscribed, so Semper wakes it
    const said = (runId: string, entryId: string, text: string, at: number, extra: { ask?: Ask } = {}) =>
      create(MessageSchema, { entryId, runId, role: MessageRole.BOT, text, at: ago(at), atSource: TimeSource.ENTRY, ...extra });
    a.night.forEach((r, i) => {
      const id = `demo-${a.name}-${i + 1}`;
      const end = r.ago - r.took;
      const artifacts = r.link ? [{ id: `${id}-a1`, kind: "link", ...r.link }] : [];
      out.runs.push(
        create(RunSchema, {
          id,
          botKey,
          state: RunState.SUCCEEDED,
          source: RunSource.RECEIPT,
          trigger: RunTrigger.UNKNOWN,
          summary: r.summary,
          openedAt: ago(r.ago),
          lastActivityAt: ago(end),
          closedAt: ago(end),
          artifacts,
          receipt: { v: 1, status: ReceiptStatus.OK, summary: r.summary, artifacts },
          messageCount: 2,
        }),
      );
      out.messages.set(id, [said(id, `${id}-in`, `Checked in: ${r.title}`, r.ago), said(id, `${id}-out`, r.summary, end)]);
    });
    const id = `demo-${a.name}-ask`;
    const ask = create(AskSchema, {
      kind: "choice",
      entryId: `ask_demo_${a.name}`,
      entryHash: `ask_demo_${a.name}-v1`,
      prompt: a.question,
      options: a.options.map((o) => ({ label: o, value: o })),
      allowCustom: true,
      actions: [AskAction.CHOOSE, AskAction.CUSTOM],
      status: "open",
    });
    out.runs.push(
      create(RunSchema, {
        id,
        botKey,
        state: RunState.WAITING_HUMAN,
        source: RunSource.INFERRED,
        trigger: RunTrigger.UNKNOWN,
        summary: a.question,
        openedAt: ago(a.askedAgo),
        lastActivityAt: ago(a.askedAgo),
        messageCount: 1,
      }),
    );
    out.messages.set(id, [said(id, ask.entryId, a.question, a.askedAgo, { ask })]);
    out.interrupts.push(
      create(InterruptSchema, {
        id: `demo-int-${a.name}-ask`,
        kind: InterruptKind.APPROVAL,
        state: InterruptState.OPEN,
        botKey,
        runId: id,
        title: a.question,
        createdAt: ago(a.askedAgo),
        ask,
      }),
    );
    out.bots.push(
      create(BotSchema, {
        botKey,
        provider: a.provider,
        providerBotId: a.name,
        name: a.name,
        title: `${providerName(a.provider)} agent`,
        description: events
          ? "Reports to Semper. Your answers and messages wait in Semper, and Semper wakes it with an MCP Event to pick them up."
          : "Reports to Semper. Your answers and messages wait in Semper until it checks for them.",
        health: BotHealth.NEEDS_YOU,
        lastActivityAt: ago(a.askedAgo),
        openRunId: id,
        openInterrupts: 1,
        receiptCompliance: 1,
        route: events ? "events" : "pickup",
      }),
    );
  }
  return out;
}
