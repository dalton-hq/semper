// Semper's own bots in the demo source (DECISIONS 339), for plain Vite and
// the tests. It mirrors the daemon's checks closely enough for the screens.
// No model runs: a bot made here is one more scripted agent.
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  AddBotConnectorRequestSchema,
  AddBotConnectorResponseSchema,
  ArchiveSemperBotRequestSchema,
  ArchiveSemperBotResponseSchema,
  BotConnectorSchema,
  BotConnectorState,
  BotHealth,
  BotSchema,
  BotToolSchema,
  GetSemperBotMemoryResponseSchema,
  ListSemperBotsResponseSchema,
  RemoveBotConnectorResponseSchema,
  SaveSemperBotRequestSchema,
  SaveSemperBotResponseSchema,
  SemperBotMemoryChangeSchema,
  SemperBotMemorySchema,
  SemperBotSchema,
  SetBotConnectorRequestSchema,
  SetBotConnectorResponseSchema,
  SetSemperBotMemoryResponseSchema,
  SignInBotConnectorResponseSchema,
  type Bot,
  type BotConnector,
  type SemperBot,
  type SemperBotMemory,
} from "../gen/semper/v1/semper_pb";
import { SEMPER_PROVIDER } from "../lib/bots";
import { previewSchedule } from "../lib/cron";
import type { SemperData } from "../lib/data";

export const DEMO_BOTS_NOTE = "This is the demo: a made-up model on this computer answers for your bots. Nothing is sent to Anthropic.";
export const DEMO_TRACKER = "bc_demo_tracker";
const DEFAULT_TOKENS = 500_000n;
const MAX_MEMORY = 2_000;

const MODELS = [
  { id: "claude-opus-5-6", name: "Claude Opus 5.6", line: "The best judgment. Costs the most." },
  { id: "claude-sonnet-5-6", name: "Claude Sonnet 5.6", line: "Half the price of Opus. Good for most daily jobs." },
  { id: "claude-haiku-5-5", name: "Claude Haiku 5.5", line: "The cheapest by far. Good for short, simple jobs." },
];

const TOOLS = [
  { name: "list_issues", title: "List issues", description: "The open issues.", reads: true },
  { name: "read_issue", title: "Read an issue", description: "One issue, with its comments.", reads: true },
  { name: "add_comment", title: "Add a comment", description: "Writes under an issue.", reads: false },
  { name: "close_issue", title: "Close an issue", description: "Closes an issue.", reads: false },
].map((t) => create(BotToolSchema, t));

interface Options {
  now: () => Date;
  /** The agents the snapshot has: a bot made here joins them. */
  roster: Bot[];
}

const refused = (words: string) => new ConnectError(words, Code.FailedPrecondition);

export function semperBotsDemo({ now, roster }: Options) {
  let seq = 0;
  let bots: SemperBot[] = [];
  let connectors: BotConnector[] = [
    create(BotConnectorSchema, {
      id: DEMO_TRACKER,
      name: "Tracker",
      url: "https://tracker.example.com/mcp",
      auth: "none",
      state: BotConnectorState.READY,
      tools: TOOLS,
      checkedAt: timestampFromDate(now()),
    }),
  ];
  const find = (id: string) => {
    const c = connectors.find((x) => x.id === id);
    if (!c) throw new ConnectError("This connector was removed.", Code.NotFound);
    return c;
  };
  const put = (c: BotConnector) => {
    connectors = connectors.map((x) => (x.id === c.id ? c : x));
    return c;
  };
  const memories = new Map<string, SemperBotMemory>();
  const memoryOf = (id: string) => memories.get(id) ?? create(SemperBotMemorySchema, { version: "0", maxChars: MAX_MEMORY });
  const lines = (text: string) => text.split("\n").filter(Boolean);
  const inRoster = (b: SemperBot) => {
    const i = roster.findIndex((x) => x.botKey === b.botKey);
    const seen = create(BotSchema, {
      ...(i >= 0 ? roster[i] : { health: BotHealth.IDLE }),
      botKey: b.botKey,
      provider: SEMPER_PROVIDER,
      providerBotId: b.id,
      name: b.name,
      title: "Semper bot",
      description: b.job,
      gone: b.archived,
    });
    if (i >= 0) roster[i] = seen;
    else roster.push(seen);
  };
  const keep = (b: SemperBot) => {
    bots = bots.some((x) => x.id === b.id) ? bots.map((x) => (x.id === b.id ? b : x)) : [...bots, b];
    inRoster(b);
    return b;
  };

  const methods: Pick<
    SemperData,
    | "listSemperBots"
    | "saveSemperBot"
    | "archiveSemperBot"
    | "getSemperBotMemory"
    | "setSemperBotMemory"
    | "addBotConnector"
    | "signInBotConnector"
    | "setBotConnector"
    | "removeBotConnector"
  > = {
    async listSemperBots() {
      return create(ListSemperBotsResponseSchema, {
        bots: [...bots.filter((b) => !b.archived), ...bots.filter((b) => b.archived)],
        connectors,
        model: { available: true, where: "anthropic", host: "api.anthropic.com", keySet: true, whyNot: DEMO_BOTS_NOTE },
        models: MODELS,
        defaultModel: MODELS[0]!.id,
        defaultDailyTokens: DEFAULT_TOKENS,
        webAvailable: true,
      });
    },
    async saveSemperBot(req) {
      const r = create(SaveSemperBotRequestSchema, req);
      const b = r.bot;
      if (!b) throw new ConnectError("Say which bot to save.", Code.InvalidArgument);
      const name = b.name.trim().replace(/\s+/g, " ");
      if (!name) throw refused("Give the bot a name.");
      if (!b.job.trim()) throw refused("Say what the bot is for: its job, in your own words.");
      const when = b.schedule ? previewSchedule(b.schedule, b.timeZone, now()) : undefined;
      if (when?.error) throw refused(when.error);
      const cur = bots.find((x) => x.id === b.id);
      if (b.id && !cur) throw new ConnectError("Semper has no such bot.", Code.NotFound);
      if (cur && r.baseVersion !== cur.version) throw refused("This bot changed since you opened it. Open it again, then make your change.");
      seq += 1;
      const id = cur?.id ?? `demo-own-${seq}`;
      const next = b.schedulePaused ? undefined : when?.nextDue[0];
      const saved = keep(
        create(SemperBotSchema, {
          ...b,
          id,
          botKey: `${SEMPER_PROVIDER}:${id}`,
          name,
          job: b.job.trim(),
          model: b.model || MODELS[0]!.id,
          dailyTokens: b.dailyTokens || DEFAULT_TOKENS,
          archived: cur?.archived ?? false,
          version: String(seq),
          createdAt: cur?.createdAt ?? timestampFromDate(now()),
          nextRunAt: next ? timestampFromDate(next) : undefined,
          tokensToday: cur?.tokensToday ?? 0n,
        }),
      );
      return create(SaveSemperBotResponseSchema, { bot: saved });
    },
    async getSemperBotMemory(req) {
      return create(GetSemperBotMemoryResponseSchema, { memory: memoryOf(req.botId ?? "") });
    },
    async setSemperBotMemory(req) {
      const id = req.botId ?? "";
      const cur = memoryOf(id);
      const text = req.clear
        ? ""
        : (req.text ?? "")
            .split("\n")
            .map((l) => l.trim())
            .filter(Boolean)
            .join("\n");
      if (!req.clear && req.baseVersion !== cur.version) throw refused("What it remembers changed while you were writing. Look at what it says now, then save again.");
      if (text.length > MAX_MEMORY) throw refused("Keep it to 2,000 characters: the bot reads all of it in every chat and run.");
      const change = create(SemperBotMemoryChangeSchema, {
        at: timestampFromDate(now()),
        byPerson: true,
        added: lines(text).filter((l) => !lines(cur.text).includes(l)),
        removed: req.clear ? [] : lines(cur.text).filter((l) => !lines(text).includes(l)),
        before: req.clear ? "" : cur.text,
      });
      const next = create(SemperBotMemorySchema, {
        ...cur,
        text,
        version: String(Number(cur.version) + 1),
        changes: req.clear ? [change] : [change, ...cur.changes],
      });
      if (req.clear || text !== cur.text) memories.set(id, next);
      return create(SetSemperBotMemoryResponseSchema, { memory: memoryOf(id) });
    },
    async archiveSemperBot(req) {
      const r = create(ArchiveSemperBotRequestSchema, req);
      const cur = bots.find((x) => x.id === r.botId);
      if (!cur) throw new ConnectError("Semper has no such bot.", Code.NotFound);
      return create(ArchiveSemperBotResponseSchema, { bot: keep(create(SemperBotSchema, { ...cur, archived: r.archived })) });
    },
    async addBotConnector(req) {
      const r = create(AddBotConnectorRequestSchema, req);
      if (!r.name.trim()) throw new ConnectError("Give the connector a name.", Code.InvalidArgument);
      if (!/^https:\/\/[^\s/]+/.test(r.url.trim()) && !/^http:\/\/(127\.0\.0\.1|localhost)(:|\/|$)/.test(r.url.trim())) {
        throw new ConnectError("Use https. Plain http works only for a server on this computer.", Code.InvalidArgument);
      }
      seq += 1;
      // A made-up server: an address with "sign-in" in it asks for one, as many real ones do.
      const signIn = r.url.includes("sign-in") && !r.token;
      const c = create(BotConnectorSchema, {
        id: `bc_demo_${seq}`,
        name: r.name.trim(),
        url: r.url.trim(),
        auth: r.token ? "token" : signIn ? "oauth" : "none",
        state: signIn ? BotConnectorState.SIGNED_OUT : BotConnectorState.READY,
        why: signIn ? `${r.name.trim()} asks you to sign in.` : "",
        tools: signIn ? [] : TOOLS,
        checkedAt: timestampFromDate(now()),
      });
      connectors = [...connectors, c];
      return create(AddBotConnectorResponseSchema, { connector: c });
    },
    async signInBotConnector(req) {
      const c = find(req.connectorId ?? "");
      // Nothing to sign in to here: it is ready the next time it is read.
      put(create(BotConnectorSchema, { ...c, state: BotConnectorState.READY, why: "", tools: TOOLS }));
      return create(SignInBotConnectorResponseSchema, { url: "https://sign-in.example.com/authorize" });
    },
    async setBotConnector(req) {
      const r = create(SetBotConnectorRequestSchema, req);
      const c = find(r.connectorId);
      if (r.name !== undefined && !r.name.trim()) throw new ConnectError("Give the connector a name.", Code.InvalidArgument);
      const next = create(BotConnectorSchema, { ...c, name: r.name?.trim() ?? c.name, askAll: r.askAll ?? c.askAll, ...(r.token ? { auth: "token" } : {}), checkedAt: timestampFromDate(now()) });
      return create(SetBotConnectorResponseSchema, { connector: put(next) });
    },
    async removeBotConnector(req) {
      find(req.connectorId ?? "");
      connectors = connectors.filter((c) => c.id !== req.connectorId);
      bots = bots.map((b) => create(SemperBotSchema, { ...b, connectorIds: b.connectorIds.filter((id) => id !== req.connectorId) }));
      return create(RemoveBotConnectorResponseSchema, {});
    },
  };
  return { methods };
}
