// The control plane in the demo (DECISIONS 204 to 209): Stop all, a run's
// asks answered at once, every platform's rules, and the history of what
// you did, built on the demo's own verbs so they behave as the daemon's do.
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampDate, timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  ActionState,
  ActionStatusSchema,
  AgentRulesSchema,
  AnswerAsksResponseSchema,
  AskAction,
  BotHealth,
  Client,
  HistoryEntrySchema,
  HistoryKind,
  InterruptState,
  ListHistoryResponseSchema,
  ListRulesResponseSchema,
  PlatformRulesSchema,
  PreviewStopAllResponseSchema,
  RoutineAction,
  RoutineState,
  RulePolicy,
  RuleSchema,
  StopAgentsResponseSchema,
  StopResultSchema,
  StopRoutineSchema,
  StopTargetSchema,
  Verb,
  type AnswerAskResponse,
  type Bot,
  type HistoryEntry,
  type Interrupt,
  type ProviderStatus,
  type Run,
  type SemperService,
} from "../gen/semper/v1/semper_pb";
import { workingNow } from "../lib/agents";
import { batchable } from "../lib/askBatch";
import type { SemperData } from "../lib/data";
import { providerName } from "../lib/proto";

type Req<M extends keyof typeof SemperService.method> = MessageInitShape<(typeof SemperService.method)[M]["input"]>;

interface Deps {
  /** The agents as the daemon shows them now. */
  bots: () => readonly Bot[];
  interrupts: () => readonly Interrupt[];
  runs: () => readonly Run[];
  providers: () => readonly ProviderStatus[];
  clock: () => Date;
  /** Stop all turns Keep going off for every agent (DECISIONS 288). */
  keepGoingOff?: () => void;
}

/** Words for each answer, as the daemon's history says them (internal/api/history.go). */
function answerWhat(action: AskAction, askKind: string, values: readonly string[], text: string): string {
  switch (action) {
    case AskAction.APPROVE:
      return askKind === "connect" ? "Allow this time" : "Approve once";
    case AskAction.DENY:
      return "Deny";
    case AskAction.SKIP:
      return "Skip";
    case AskAction.CHOOSE:
      return `Choose: ${values.join(", ")}`;
    case AskAction.CHANGE:
      return `Ask for changes: ${text}`;
    case AskAction.SEND_DRAFT:
      return "Send it";
    case AskAction.DISCARD:
      return "Discard";
    case AskAction.SIGN_IN:
      return "Sign in";
    case AskAction.GIVE_SECRET:
      return "Send the secret";
  }
  return "Answer";
}

const ROUTINE_WHAT: Partial<Record<RoutineAction, string>> = {
  [RoutineAction.RUN_NOW]: "Run now",
  [RoutineAction.PAUSE]: "Pause",
  [RoutineAction.RESUME]: "Resume",
};

/** One command for the history, as the demo records it. */
interface LogEntry {
  kind: HistoryKind;
  botKey: string;
  what: string;
  shown: string;
  client: Client;
  runId?: string;
  entryId?: string;
  interruptId?: string;
  state?: ActionState;
}

/** The calls this file adds. */
export type ControlCalls = "previewStopAll" | "stopAgents" | "answerAsks" | "listRules" | "listHistory";

/** The demo's calls, with the control plane's added and every command kept for the history. */
export function withControl(api: Omit<SemperData, ControlCalls>, d: Deps): SemperData {
  const history: HistoryEntry[] = [];
  let seq = 0n;
  const botOf = (botKey: string) => d.bots().find((b) => b.botKey === botKey);
  const log = (e: LogEntry, together = "") => {
    seq += 1n;
    history.unshift(
      create(HistoryEntrySchema, { ...e, seq, at: timestampFromDate(d.clock()), agentName: botOf(e.botKey ?? "")?.name ?? "", togetherId: together }),
    );
  };
  const canStop = (b: Bot) => d.providers().some((p) => p.provider === b.provider && p.verbs.includes(Verb.STOP));

  const answerAsk = async (req: Req<"answerAsk">, together = ""): Promise<AnswerAskResponse> => {
    const it = d.interrupts().find((i) => i.id === req.interruptId);
    const res = await api.answerAsk(req);
    if (it) {
      log(
        {
          kind: HistoryKind.ANSWER,
          botKey: it.botKey,
          what: answerWhat(req.action ?? AskAction.UNSPECIFIED, it.ask?.kind ?? "", req.values ?? [], req.text ?? ""),
          shown: it.ask?.prompt || it.title,
          client: req.client ?? Client.UNSPECIFIED,
          runId: it.runId,
          entryId: it.ask?.entryId ?? "",
          interruptId: it.id,
          state: res.status?.state ?? ActionState.QUEUED,
        },
        together,
      );
    }
    return res;
  };

  const stopRun = async (req: Req<"stopRun">, together = "") => {
    const b = botOf(req.botKey ?? "");
    const res = await api.stopRun(req);
    const run = d.runs().find((r) => r.id === (req.runId || b?.openRunId));
    log(
      { kind: HistoryKind.STOP, botKey: req.botKey ?? "", what: "Stop", shown: run?.summary ?? "", client: req.client ?? Client.UNSPECIFIED, runId: run?.id ?? "", state: ActionState.QUEUED },
      together,
    );
    return res;
  };

  const actOnRoutine = async (req: Req<"actOnRoutine">, together = "") => {
    const r = botOf(req.botKey ?? "")?.routines.find((x) => x.id === req.routineId);
    const res = await api.actOnRoutine(req);
    log(
      {
        kind: HistoryKind.ROUTINE,
        botKey: req.botKey ?? "",
        what: ROUTINE_WHAT[req.action ?? RoutineAction.UNSPECIFIED] ?? "Routine",
        shown: r?.name ?? "",
        client: req.client ?? Client.UNSPECIFIED,
        state: ActionState.QUEUED,
      },
      together,
    );
    return res;
  };

  return {
    ...api,
    answerAsk: (req) => answerAsk(req),
    stopRun: (req) => stopRun(req),
    actOnRoutine: (req) => actOnRoutine(req),
    async sendPrompt(req) {
      const res = await api.sendPrompt(req);
      log({ kind: HistoryKind.SEND, botKey: req.botKey ?? "", what: "Send", shown: req.text ?? "", client: req.client ?? Client.UNSPECIFIED, state: ActionState.QUEUED });
      return res;
    },
    async snoozeInterrupt(req) {
      const it = d.interrupts().find((i) => i.id === req.interruptId);
      const res = await api.snoozeInterrupt(req);
      if (it) log({ kind: HistoryKind.SNOOZE, botKey: it.botKey, what: "Not now", shown: it.title, client: req.client ?? Client.UNSPECIFIED, interruptId: it.id, runId: it.runId });
      return res;
    },
    async dismissInterrupt(req) {
      const it = d.interrupts().find((i) => i.id === req.interruptId);
      const res = await api.dismissInterrupt(req);
      if (it)
        log({
          kind: HistoryKind.DISMISS,
          botKey: it.botKey,
          what: req.markDutyMet ? "Mark as done" : "Dismiss",
          shown: it.title,
          client: req.client ?? Client.UNSPECIFIED,
          interruptId: it.id,
          runId: it.runId,
        });
      return res;
    },

    async previewStopAll() {
      const runs = d.runs();
      // As the daemon's review (internal/api/stopall.go): mid-run whatever its light, Needs you first, then the newest.
      const last = (b: Bot) => (b.lastActivityAt ? timestampDate(b.lastActivityAt).getTime() : 0);
      const working = d
        .bots()
        .filter(workingNow)
        .sort((a, b) => Number(b.health === BotHealth.NEEDS_YOU) - Number(a.health === BotHealth.NEEDS_YOU) || last(b) - last(a));
      return create(PreviewStopAllResponseSchema, {
        at: timestampFromDate(d.clock()),
        targets: working.map((b) =>
          create(StopTargetSchema, {
            botKey: b.botKey,
            name: b.name,
            appName: providerName(b.provider),
            runId: b.openRunId,
            doing: runs.find((r) => r.id === b.openRunId)?.summary ?? "",
            canStop: canStop(b),
            whyNot: canStop(b) ? "" : `Semper cannot stop it. Open ${providerName(b.provider)}.`,
            routines: b.routines
              .filter((r) => r.state === RoutineState.ACTIVE && r.actions.includes(RoutineAction.PAUSE))
              .map((r) => create(StopRoutineSchema, { routineId: r.id, name: r.name, schedule: r.schedule || r.scheduleNote })),
          }),
        ),
      });
    },
    async stopAgents(req) {
      const agents = req.agents ?? [];
      if (agents.length === 0 || agents.length > 100) throw new ConnectError("name 1 to 100 agents to stop, as the review listed them", Code.InvalidArgument);
      const together = `stop-all:${req.clientRequestId ?? ""}`;
      d.keepGoingOff?.();
      const refused = (botKey: string, verb: Verb, e: unknown, more: MessageInitShape<typeof ActionStatusSchema> = {}) =>
        create(ActionStatusSchema, { ...more, botKey, verb, state: ActionState.REJECTED, error: e instanceof ConnectError ? e.rawMessage : String(e) });
      const results = [];
      for (const a of agents) {
        const botKey = a.botKey ?? "";
        const b = botOf(botKey);
        let stop;
        try {
          if (!b || !canStop(b)) throw new ConnectError(`Semper cannot stop it. Open ${providerName(b?.provider ?? "")}.`, Code.FailedPrecondition);
          stop = (await stopRun({ botKey, runId: a.runId ?? "", clientRequestId: `${req.clientRequestId ?? ""}:stop:${botKey}`, client: req.client }, together)).status;
        } catch (e) {
          stop = refused(botKey, Verb.STOP, e, { runId: a.runId ?? "" });
        }
        const pauses = [];
        for (const id of a.pauseRoutineIds ?? []) {
          try {
            pauses.push(
              (
                await actOnRoutine(
                  { botKey, routineId: id, action: RoutineAction.PAUSE, clientRequestId: `${req.clientRequestId ?? ""}:pause:${botKey}/${id}`, client: req.client },
                  together,
                )
              ).status,
            );
          } catch (e) {
            pauses.push(refused(botKey, Verb.ROUTINE, e, { routineId: id, routineAction: RoutineAction.PAUSE }));
          }
        }
        results.push(create(StopResultSchema, { botKey, stop, pauses: pauses.filter((p) => p !== undefined) }));
      }
      return create(StopAgentsResponseSchema, { results });
    },
    async answerAsks(req) {
      const asks = req.asks ?? [];
      const action = req.action ?? AskAction.UNSPECIFIED;
      if (action !== AskAction.APPROVE && action !== AskAction.DENY) throw new ConnectError("approve or deny them, nothing else, together", Code.InvalidArgument);
      if (asks.length < 2 || asks.length > 20) throw new ConnectError("answer 2 to 20 asks together, as the review listed them", Code.InvalidArgument);
      // Checked before any answer goes, like the daemon: all or none.
      const runs = new Set<string>();
      for (const a of asks) {
        const it = d.interrupts().find((i) => i.id === a.interruptId);
        if (!it?.ask || (it.state !== InterruptState.OPEN && it.state !== InterruptState.SNOOZED)) throw new ConnectError("One of these asks is no longer open.", Code.FailedPrecondition);
        if (!batchable(it)) throw new ConnectError("Answer this one on its own.", Code.FailedPrecondition);
        if (a.entryHash !== it.ask.entryHash) throw new ConnectError("One of these asks changed since you saw it. Look again.", Code.FailedPrecondition);
        runs.add(it.runId);
      }
      if (runs.size !== 1) throw new ConnectError("These asks are from different runs. Answer each run's on its own.", Code.FailedPrecondition);
      const together = `answers:${req.clientRequestId ?? ""}`;
      const answers = [];
      for (const a of asks) {
        answers.push(
          await answerAsk(
            { interruptId: a.interruptId, entryHash: a.entryHash, action, clientRequestId: `${req.clientRequestId ?? ""}:answer:${a.interruptId}`, client: req.client },
            together,
          ),
        );
      }
      return create(AnswerAsksResponseSchema, { answers });
    },
    async listRules() {
      // As the daemon: a platform is connected when one of its providers runs (DECISIONS 245).
      const running = new Set(d.providers().filter((p) => p.credentialSource !== "").map((p) => p.provider));
      const claude = d.bots().filter((b) => b.provider === "claude" && !b.gone && !b.isGroup);
      return create(ListRulesResponseSchema, {
        platforms: DEMO_PLATFORMS.map(({ providers, ...p }) =>
          create(PlatformRulesSchema, {
            ...p,
            connected: providers.some((id) => running.has(id)),
            agents:
              p.platform === "claude" && running.has("claude")
                ? claude.map((b) =>
                    create(AgentRulesSchema, {
                      botKey: b.botKey,
                      name: b.name,
                      rules: [
                        create(RuleSchema, { what: "Every built-in tool", policy: RulePolicy.ALLOW, words: "Runs without asking", byDefault: true }),
                        create(RuleSchema, { what: "bash", policy: RulePolicy.ASK, words: "Asks you every time" }),
                        create(RuleSchema, { what: "Every tool from github", policy: RulePolicy.ASK, words: "Asks you every time", byDefault: true }),
                      ],
                    }),
                  )
                : [],
          }),
        ),
      });
    },
    async listHistory(req) {
      const words = (req.query ?? "").toLowerCase().split(/\s+/).filter(Boolean);
      const kinds = new Set(req.kinds ?? []);
      const limit = req.limit || 50;
      const before = req.beforeSeq ?? 0n;
      const all = history.filter(
        (e) =>
          (before === 0n || e.seq < before) &&
          (!req.botKey || e.botKey === req.botKey) &&
          (kinds.size === 0 || kinds.has(e.kind)) &&
          words.every((w) => [e.what, e.shown, e.agentName, e.botKey, e.note].join("\u0000").toLowerCase().includes(w)),
      );
      const entries = all.slice(0, limit);
      return create(ListHistoryResponseSchema, { entries, nextBeforeSeq: all.length > limit ? (entries.at(-1)?.seq ?? 0n) : 0n });
    },
  };
}

/** The platforms Rules names, in the daemon's order (internal/api/rules.go, DECISIONS 280), with the providers that read each. */
const DEMO_PLATFORMS = [
  {
    platform: "grokbot",
    providers: ["grokbot-official"],
    name: "Grok Bot",
    line: "Grok Bot keeps its rules in its own app, with Auto Review on by default. Semper cannot read them.",
    openUrl: "https://docs.grok.com/grok-bot/approvals-security-and-privacy",
    openLabel: "How Grok Bot asks",
  },
  {
    platform: "hermes",
    providers: ["hermes"],
    name: "Hermes Agent",
    line: "Hermes keeps its approval mode and allowlist in its config file, on the computer it runs on. Its API does not show them, so Semper cannot read them.",
    openUrl: "https://hermesagent.com/docs/user-guide/security",
    openLabel: "How Hermes asks",
  },
  {
    platform: "duet",
    providers: ["claude-duet"],
    name: "Claude Duet",
    line: "Duet keeps its rules in its app, under Settings, Rules. Semper cannot read them.",
    openUrl: "https://support.claude.com/en/articles/17631495-get-started-with-claude-duet",
    openLabel: "How Duet asks",
  },
  {
    platform: "dots",
    providers: ["openai-dots"],
    name: "OpenAI dots",
    line: "dots decides in its own automatic review whether to go ahead, ask you or hand over. You answer in ChatGPT's Activity view. Semper cannot read its rules.",
    openUrl: "https://learn.chatgpt.com/docs/dots/controls",
    openLabel: "How dots asks",
  },
  {
    platform: "muse",
    providers: ["meta-muse"],
    name: "Meta Muse",
    line: "Muse asks in its own app, and keeps what you allow under Settings, Connectors. Semper cannot read it.",
    openUrl: "https://platform.muse.ai/docs",
    openLabel: "How Muse asks",
  },
  {
    platform: "rakazo",
    providers: ["rakazo"],
    name: "Rakazo",
    line: "Rakazo keeps its mode and its Allow and Block lists in its own app, under Settings, Approvals. Semper cannot read them.",
    openUrl: "https://rakazo.com/docs/approvals/",
    openLabel: "How Rakazo asks",
  },
  {
    platform: "own",
    providers: ["local"],
    name: "Your own bots",
    line: "Your own bots do what you let them do on this computer. Semper does not hold them back: they ask you only when they are made to.",
    openUrl: "",
    openLabel: "",
  },
  {
    platform: "claude",
    providers: ["claude"],
    name: "Claude Managed Agents",
    line: "From each agent's settings. A session can change them for itself: Semper shows the agent's.",
    openUrl: "https://platform.claude.com/docs/en/managed-agents/permission-policies",
    openLabel: "How Claude's rules work",
  },
];
