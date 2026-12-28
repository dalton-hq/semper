// Two group chats beside the demo's agents, for tests: launch, where blog and
// social answer together, and reliability, one of three. A platform with
// group chats of its own reports them like this; none in the demo does.
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import {
  BotHealth,
  BotSchema,
  GetRunResponseSchema,
  ListRunsResponseSchema,
  MessageRole,
  MessageSchema,
  RunSchema,
  RunSource,
  RunState,
  RunTrigger,
  TimeSource,
  type Bot,
  type Message,
  type Run,
} from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";

const M = 60_000;
const S = 1_000;
const H = 60 * M;

export const LAUNCH = "hermes:demo-launch";
export const RELIABILITY = "hermes:demo-reliability";

const KEYS: Record<string, string> = {
  blog: "claude:demo-blog",
  social: "hermes:demo-social",
  research: "hermes:demo-research",
  triage: "claude:demo-triage",
  muninn: "hermes:demo-muninn",
};

interface Chat {
  key: string;
  name: string;
  description: string;
  members: string[];
  trigger: RunTrigger;
  says: { at: number; author?: string; text: string }[];
}

const CHATS: Chat[] = [
  {
    key: LAUNCH,
    name: "launch",
    description: "Group chat: blog and social plan the launch post.",
    members: ["blog", "social"],
    trigger: RunTrigger.USER,
    says: [
      { at: -50 * M, text: "Who takes the launch post this week?" },
      { at: -49 * M, author: "blog", text: "I will draft it tonight and open a pull request." },
      { at: -49 * M + 20 * S, author: "blog", text: "The outline is in the pull request's description, if you want to read it first." },
      { at: -48 * M, author: "social", text: "I will schedule it for Thursday once blog's draft is merged." },
    ],
  },
  {
    key: RELIABILITY,
    name: "reliability",
    description: "",
    members: ["research", "triage", "muninn"],
    trigger: RunTrigger.SCHEDULE,
    says: [
      { at: -3 * H, author: "research", text: "Two incidents this week, both from memory limits on the worker pool." },
      { at: -3 * H + M, author: "triage", text: "I filed both. The second one paged twice before anyone looked." },
      { at: -3 * H + 2 * M, author: "muninn", text: "Linked both to the open issue about worker memory, so the fix has one place." },
      { at: -3 * H + 3 * M, author: "research", text: "I will add a short note on memory limits to next week's brief." },
    ],
  },
];

/** The demo with the two group chats in it. */
export function withGroupChats(data: SemperData, now: Date): SemperData {
  const start = now.getTime() - 9 * S;
  const ts = (rel: number) => timestampFromDate(new Date(start + rel));
  const bots: Bot[] = [];
  const runs: Run[] = [];
  const messages = new Map<string, Message[]>();
  for (const c of CHATS) {
    const id = `demo-${c.name}-1`;
    const last = ts(c.says.at(-1)!.at);
    bots.push(
      create(BotSchema, {
        botKey: c.key,
        provider: "hermes",
        providerBotId: `demo-${c.name}`,
        name: c.name,
        title: c.name,
        description: c.description,
        health: BotHealth.IDLE,
        isGroup: true,
        memberBotKeys: c.members.map((m) => KEYS[m]!),
        lastActivityAt: last,
        receiptCompliance: 0,
      }),
    );
    runs.push(
      create(RunSchema, {
        id,
        botKey: c.key,
        state: RunState.SETTLED,
        source: RunSource.INFERRED,
        trigger: c.trigger,
        summary: c.says.find((m) => m.author)?.text ?? "",
        openedAt: ts(c.says[0]!.at),
        lastActivityAt: last,
        closedAt: last,
        messageCount: c.says.length,
      }),
    );
    messages.set(
      id,
      c.says.map((m, i) =>
        create(MessageSchema, {
          entryId: `${id}-e${i + 1}`,
          runId: id,
          role: m.author ? MessageRole.BOT : MessageRole.USER,
          text: m.text,
          at: ts(m.at),
          atSource: TimeSource.ENTRY,
          author: m.author ?? "",
          authorBotKey: m.author ? KEYS[m.author]! : "",
        }),
      ),
    );
  }
  return {
    ...data,
    async getSnapshot(req, opts) {
      const snap = await data.getSnapshot(req, opts);
      snap.bots.push(...bots);
      snap.recentRuns.push(...runs);
      return snap;
    },
    async listRuns(req, opts) {
      const mine = runs.filter((r) => r.botKey === req.botKey);
      return mine.length > 0 ? create(ListRunsResponseSchema, { runs: mine }) : data.listRuns(req, opts);
    },
    async getRun(req, opts) {
      const run = runs.find((r) => r.id === req.runId);
      return run ? create(GetRunResponseSchema, { run, messages: messages.get(run.id) ?? [] }) : data.getRun(req, opts);
    },
  };
}
