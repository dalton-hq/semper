// Official mode in the demo (DECISIONS 175). It mirrors the daemon's demo
// (internal/daemon/officialdemo.go): scout, a made-up agent that reports to
// Semper through its MCP server, has one run it reported and one question
// open. Nothing leaves the page. The setup calls answer like the daemon's,
// with a made-up key and port.
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  ArtifactSchema,
  AskAction,
  AskSchema,
  BotHealth,
  BotSchema,
  GetOfficialSetupResponseSchema,
  InterruptKind,
  InterruptSchema,
  InterruptState,
  MessageRole,
  MessageSchema,
  OfficialAgentSchema,
  OfficialSetupSchema,
  OfficialTailscaleSchema,
  ProviderHealth,
  ProviderStatusSchema,
  ReceiptSchema,
  ReceiptStatus,
  RunSchema,
  RunSource,
  RunState,
  RunTrigger,
  SetOfficialAgentResponseSchema,
  SetUpOfficialResponseSchema,
  TimeSource,
  TurnOffOfficialResponseSchema,
  type Bot,
  type Interrupt,
  type Message,
  type OfficialSetup,
  type ProviderStatus,
  type Run,
} from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { OFFICIAL_PROVIDER } from "../lib/official";

const S = 1_000;
const M = 60 * S;
const H = 60 * M;

export const SCOUT = `${OFFICIAL_PROVIDER}:scout`;
export const SCOUT_ASK_ENTRY = "ask_demo_scout_1";
export const DEMO_OFFICIAL_KEY = "semper_mcp_demo_not_a_real_key";
const DEMO_PORT = 7725;
const DEMO_TAILNET = "demo-mac.tail0000.ts.net";

/** The Go adapter's words for an agent whose answers wait in Semper. */
const PICKUP_DESCRIPTION =
  "Reports to Semper. Your answers and messages wait in Semper until it checks for them. Add its webhook routine to send them at once.";

/** The demo's skill, as the daemon embeds it (internal/official/skill.md), shortened. */
const DEMO_SKILL = [
  "# Report to Semper",
  "",
  "You report your work to Semper, the person's inbox for their agents, through the Semper connector.",
  "",
  "1. Start with `semper_checkin`.",
  "2. If answers wait, call `semper_answers` and act on them.",
  "3. When the person must decide, call `semper_ask`. It does not wait.",
  "4. Before something the person wants to approve first, call `semper_ask_approval`. Do it only once it is approved.",
  "5. End with `semper_report`.",
  "",
  "Never put secrets, passwords or tokens in a Semper call.",
].join("\n");

const SCOUT_ASK: MessageInitShape<typeof AskSchema> = {
  kind: "choice",
  entryId: SCOUT_ASK_ENTRY,
  entryHash: `${SCOUT_ASK_ENTRY}-v1`,
  prompt: "Which source should I read first tomorrow?",
  options: [
    { label: "Hacker News", value: "Hacker News" },
    { label: "GitHub releases", value: "GitHub releases" },
    { label: "Lobsters", value: "Lobsters" },
  ],
  allowCustom: true,
  actions: [AskAction.CHOOSE, AskAction.CUSTOM],
  status: "open",
  details: [{ key: "urgency", value: "normal" }],
};

/** scout: its bot, its two runs and the question it asked, as the daemon reports them. */
export function scoutDemo(now: Date): { bots: Bot[]; runs: Run[]; messages: Map<string, Message[]>; interrupts: Interrupt[] } {
  const ts = (ms: number) => timestampFromDate(new Date(now.getTime() + ms));
  const link = "https://github.com/example/agent-kit/releases/tag/v2.4.0";
  const reported = create(RunSchema, {
    id: "demo-scout-1",
    botKey: SCOUT,
    state: RunState.SUCCEEDED,
    source: RunSource.RECEIPT,
    trigger: RunTrigger.UNKNOWN,
    summary: "Read 14 release notes. Two change how your agents sign in.",
    openedAt: ts(-2 * H),
    lastActivityAt: ts(-2 * H + 3 * M),
    closedAt: ts(-2 * H + 3 * M),
    messageCount: 2,
    artifacts: [create(ArtifactSchema, { kind: "link", url: link, title: "agent-kit 2.4.0 release notes" })],
    receipt: create(ReceiptSchema, {
      v: 1,
      status: ReceiptStatus.OK,
      summary: "Read 14 release notes. Two change how your agents sign in.",
      artifacts: [create(ArtifactSchema, { kind: "link", url: link, title: "agent-kit 2.4.0 release notes" })],
    }),
  });
  const asking = create(RunSchema, {
    id: "demo-scout-2",
    botKey: SCOUT,
    state: RunState.WAITING_HUMAN,
    source: RunSource.INFERRED,
    trigger: RunTrigger.UNKNOWN,
    summary: "Checked in: Plan tomorrow's scan",
    openedAt: ts(-6 * M),
    lastActivityAt: ts(-5 * M),
    messageCount: 2,
  });
  const msg = (runId: string, entryId: string, text: string, at: number, extra = {}) =>
    create(MessageSchema, { entryId, runId, role: MessageRole.BOT, text, at: ts(at), atSource: TimeSource.ENTRY, ...extra });
  const messages = new Map<string, Message[]>([
    [
      reported.id,
      [
        msg(reported.id, "chk_demo_scout_1", "Checked in: Morning scan of release notes", -2 * H),
        msg(reported.id, "rep_demo_scout_1", "Read 14 release notes. Two change how your agents sign in.", -2 * H + 3 * M),
      ],
    ],
    [
      asking.id,
      [
        msg(asking.id, "chk_demo_scout_2", "Checked in: Plan tomorrow's scan", -6 * M),
        msg(asking.id, SCOUT_ASK_ENTRY, SCOUT_ASK.prompt ?? "", -5 * M, { ask: create(AskSchema, SCOUT_ASK) }),
      ],
    ],
  ]);
  const bot = create(BotSchema, {
    botKey: SCOUT,
    provider: OFFICIAL_PROVIDER,
    providerBotId: "scout",
    name: "scout",
    title: "Grok Bot agent",
    description: PICKUP_DESCRIPTION,
    health: BotHealth.NEEDS_YOU,
    lastActivityAt: ts(-5 * M),
    openRunId: asking.id,
    openInterrupts: 1,
    receiptCompliance: 1,
    route: "pickup",
  });
  const ask = create(InterruptSchema, {
    id: "demo-int-scout-ask",
    kind: InterruptKind.APPROVAL,
    state: InterruptState.OPEN,
    botKey: SCOUT,
    runId: asking.id,
    title: SCOUT_ASK.prompt ?? "",
    details: [{ key: "urgency", value: "normal" }],
    createdAt: ts(-5 * M),
    ask: create(AskSchema, SCOUT_ASK),
  });
  return { bots: [bot], runs: [reported, asking], messages, interrupts: [ask] };
}

/** True for an agent of the demo that reports to Semper. */
export function isOfficialKey(botKey: string): boolean {
  return botKey.startsWith(`${OFFICIAL_PROVIDER}:`);
}

type OfficialMethods = Pick<SemperData, "getOfficialSetup" | "setUpOfficial" | "setOfficialAgent" | "turnOffOfficial">;

/**
 * The setup calls, like the daemon's, over a made-up server. `agents` names
 * the agents that reported, from the demo's bots; `on`: official mode starts
 * on (plain Vite), else off until the setup turns it on.
 */
export function officialDemo(opts: { agents: () => string[]; now: Date; on: boolean }): { methods: OfficialMethods; provider: () => ProviderStatus | undefined } {
  let on = opts.on;
  let hasKey = opts.on;
  const set = new Map<string, { appBotId: string; webhookUrl: string }>();
  const setup = (checkTailscale: boolean): OfficialSetup => {
    const keys = [...new Set([...opts.agents(), ...set.keys()])].sort();
    return create(OfficialSetupSchema, {
      available: true,
      on,
      port: DEMO_PORT,
      hasKey,
      headerName: "Authorization",
      headerPrefix: "Bearer ",
      serveCommand: `tailscale serve --bg ${DEMO_PORT}`,
      connectorUrl: checkTailscale ? `https://${DEMO_TAILNET}/mcp` : "",
      tailscale: checkTailscale ? create(OfficialTailscaleSchema, { installed: true, loggedIn: true, dnsName: DEMO_TAILNET }) : undefined,
      skill: DEMO_SKILL,
      autoReviewRule: "Allow automatically when calling the Semper connector's tools.",
      demo: true,
      agents: keys.map((k) =>
        create(OfficialAgentSchema, {
          key: k,
          botKey: `${OFFICIAL_PROVIDER}:${k}`,
          appBotId: set.get(k)?.appBotId ?? "",
          hasWebhook: (set.get(k)?.webhookUrl ?? "") !== "",
          webhookUrl: set.get(k)?.webhookUrl ?? "",
          agentLine: `Use the Report to Semper skill. Your Semper id is ${k}.`,
          routineMessage: `Use the Report to Semper skill. Your Semper id is ${k}. Add a routine named Semper inbox that runs when a webhook fires.`,
        }),
      ),
    });
  };
  const methods: OfficialMethods = {
    async getOfficialSetup(req) {
      return create(GetOfficialSetupResponseSchema, { setup: setup(req.checkTailscale ?? false) });
    },
    async setUpOfficial(req) {
      const made = !hasKey || (req.newKey ?? false);
      on = true;
      hasKey = true;
      return create(SetUpOfficialResponseSchema, { setup: setup(false), key: made ? DEMO_OFFICIAL_KEY : "" });
    },
    async setOfficialAgent(req) {
      const key = (req.key ?? "").trim().toLowerCase();
      if (!/^[a-z0-9][a-z0-9_-]{0,47}$/.test(key)) {
        throw new ConnectError("agent must be your Semper id: lowercase letters, digits, - or _, up to 48 characters, like blog", Code.InvalidArgument);
      }
      const url = (req.webhookUrl ?? "").trim();
      // As the daemon checks it (grokofficial.DefaultPolicy): https, on one of Grok Bot's own hosts.
      if (url && !onGrokBotsHosts(url)) {
        throw new ConnectError("answers go only to Grok Bot's own hosts (cursor.sh and cursor.com, and names under them)", Code.InvalidArgument);
      }
      if (url && !(req.webhookKey ?? "").trim()) throw new ConnectError("paste the routine's key too, from its Webhook settings", Code.InvalidArgument);
      const cur = set.get(key) ?? { appBotId: "", webhookUrl: "" };
      const link = (req.shareLink ?? "").trim();
      set.set(key, {
        appBotId: link === "-" ? "" : link ? (link.split("/").filter(Boolean).at(-1) ?? "") : cur.appBotId,
        webhookUrl: req.removeWebhook ? "" : url || cur.webhookUrl,
      });
      return create(SetOfficialAgentResponseSchema, { setup: setup(false) });
    },
    async turnOffOfficial() {
      on = false;
      hasKey = false;
      return create(TurnOffOfficialResponseSchema, { setup: setup(false) });
    },
  };
  const provider = () =>
    on
      ? create(ProviderStatusSchema, {
          provider: OFFICIAL_PROVIDER,
          health: ProviderHealth.OK,
          lastPollAt: timestampFromDate(new Date(opts.now.getTime() - 4 * S)),
          lastOkAt: timestampFromDate(new Date(opts.now.getTime() - 4 * S)),
          credentialSource: "mock",
          address: `127.0.0.1:${DEMO_PORT}`,
        })
      : undefined;
  return { methods, provider };
}

/** True for an https address on cursor.sh, cursor.com or a name under one, with a path and no query. */
function onGrokBotsHosts(raw: string): boolean {
  let u: URL;
  try {
    u = new URL(raw);
  } catch {
    return false;
  }
  const host = u.hostname.toLowerCase();
  const own = ["cursor.sh", "cursor.com"].some((d) => host === d || host.endsWith(`.${d}`));
  return u.protocol === "https:" && own && (u.port === "" || u.port === "443") && u.username === "" && u.password === "" && u.search === "" && u.hash === "" && u.pathname.length > 1;
}
