// The Semper connector in the demo (DECISIONS 198 to 203). It answers like
// the daemon's demo (internal/daemon/mcpconnector.go): every platform starts
// off, the door is the Semper relay (DECISIONS 228), and the relay's
// address, Funnel and the door check are made up. The person's own address
// (281) is checked the way the daemon checks it, and nothing calls it. No
// platform ever asks to connect, so no request waits and no connection
// appears: none is ever allowed for the person (DECISIONS 283). With
// addressChange, like the daemon's --scenario demo, the Inbox shows one
// made-up card that says Claude Duet's address changed (287), until it is
// dismissed or Claude Duet is turned off. Nothing leaves this computer.
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  ConnectorAddressChangeSchema,
  ConnectorAgentSchema,
  ConnectorConnectionSchema,
  ConnectorDoorCheckSchema,
  ConnectorFunnelSchema,
  ConnectorReachSchema,
  ConnectorRelaySchema,
  ConnectorSetupSchema,
  ConnectorStopSchema,
  DismissAddressChangeResponseSchema,
  GetConnectorSetupResponseSchema,
  ListConnectionRequestsResponseSchema,
  ProviderHealth,
  ProviderStatusSchema,
  WatchConnectionRequestsResponseSchema,
  RevokeConnectorConnectionResponseSchema,
  SetConnectorDoorResponseSchema,
  TurnOffConnectorResponseSchema,
  TurnOnConnectorResponseSchema,
  type ConnectorAddressChange,
  type ConnectorRelay,
  type ConnectorSetup,
  type ProviderStatus,
} from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { CONNECTOR_PLATFORMS, type ConnectorDoor } from "../lib/connector";
import { addedIn } from "../lib/connectionRequests";

const DEMO_PORT = 7725;
const DEMO_TAILNET = "demo-mac.tail0000.ts.net";
/** The daemon's DemoRelayHost: a made-up address that nothing dials. */
export const DEMO_RELAY_DOMAIN = "relay.example";
export const DEMO_RELAY_HOST = `demodemodemodemodemo.${DEMO_RELAY_DOMAIN}`;

/** The relay's state, the door every platform uses, and the person's own address, if any. */
export interface DemoRelay {
  relay: ConnectorRelay;
  door: ConnectorDoor;
  address: string;
}

/** The daemon's official.AddressWords. */
const ADDRESS_WORDS = "Paste only the https address your tunnel shows, such as https://your-name.trycloudflare.com.";

/**
 * The daemon's official.NormalizeAddress, for the demo: https://host or
 * https://host:port, lowercase, port 443 left out; undefined for anything else.
 */
function normalizeAddress(raw: string): string | undefined {
  const s = raw.trim();
  if (s === "" || s.length > 300 || /[?#@\\\s]/.test(s)) return undefined;
  const m = /^https:\/\/([a-z0-9.-]+?)\.?(?::(\d{1,5}))?\/?$/i.exec(s);
  if (!m) return undefined;
  const host = m[1]!.toLowerCase();
  const labels = host.split(".");
  if (host.length > 253 || labels.length < 2 || labels.every((l) => /^\d+$/.test(l))) return undefined;
  if (labels.some((l) => !/^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(l))) return undefined;
  const port = m[2];
  if (port !== undefined && (Number(port) < 1 || Number(port) > 65535 || String(Number(port)) !== port)) return undefined;
  return port !== undefined && port !== "443" ? `https://${host}:${port}` : `https://${host}`;
}

type ConnectorMethods = Pick<
  SemperData,
  | "getConnectorSetup"
  | "turnOnConnector"
  | "turnOffConnector"
  | "revokeConnectorConnection"
  | "setConnectorDoor"
  | "listConnectionRequests"
  | "watchConnectionRequests"
  | "allowConnection"
  | "denyConnection"
  | "dismissAddressChange"
  | "getCloudflared"
>;

/** Who connected, per platform, as the daemon's demo has it (internal/daemon/connectordemo.go). */
const CALLBACKS: Record<string, { clientName: string; redirectHost: string }> = {
  "claude-duet": { clientName: "Claude", redirectHost: "claude.ai" },
  "openai-dots": { clientName: "ChatGPT", redirectHost: "chatgpt.com" },
  "meta-muse": { clientName: "Muse", redirectHost: "muse.ai" },
};

/** The daemon's words for a request that is not there. */
const GONE = "That request is gone. Add the connector again, then allow the new request here.";

/** The daemon's instructions text (internal/official/instructions.md), shortened: no id, each agent names itself (DECISIONS 284). */
function instructions(provider: string): string {
  const p = CONNECTOR_PLATFORMS[provider];
  const wake =
    provider === "openai-dots"
      ? "Subscribe once to Semper's `answers_waiting` event with your name. When it wakes you, call `semper_answers`."
      : "The person's words wait in Semper until you call `semper_answers`, so call it at the start of every run.";
  const app = p?.app ? `\n\nWhen you wait for an approval in ${p.app}, say so: call \`semper_ask\` with \`in_app\` set to true.` : "";
  return (
    "# Report to Semper\n\nGive `agent` a short name for yourself, like `blog`, from your own role or name. Use it in every Semper call, the same every run.\n\n" +
    "1. Start with `semper_checkin`.\n2. Call `semper_answers` and act on what waits.\n3. Ask with `semper_ask`, and with `semper_ask_approval` before what they want to approve first.\n4. End with `semper_report`.\n\n" +
    `${wake}${app}\n\nWhen the person names a deadline id for a kind of run, like \`blog-daily\`, give it as \`deadline\` in \`semper_report\`.`
  );
}

interface State {
  on: boolean;
  connections: { id: string; clientName: string; redirectHost: string; createdAt: Date }[];
  door?: { ok: boolean; words: string; at: Date };
}

/**
 * The setup calls, like the daemon's. `agents(provider)` names the demo's
 * agents of that platform; `now` is the demo's clock.
 */
export function connectorDemo(opts: {
  agents: (provider: string) => string[];
  startsOn: (provider: string) => boolean;
  now: () => Date;
  /** One made-up card that says Claude Duet's address changed (DECISIONS 287), as the daemon's --scenario demo shows. */
  addressChange?: boolean;
}): {
  methods: ConnectorMethods;
  /** Each platform that is on, as the daemon's provider list says it. */
  providers: () => ProviderStatus[];
  /** The relay's state and the door, as every platform's setup says them: for Settings, Usage (DECISIONS 274). */
  relay: () => DemoRelay;
} {
  const states = new Map<string, State>();
  // One door for every platform, as in the daemon. The address is kept while another door is picked.
  let door: ConnectorDoor = "relay";
  let address = "";
  const anyOn = () => Object.keys(CONNECTOR_PLATFORMS).some((id) => state(id).on);
  // The made-up card, and who hears of a change to it.
  let changes: ConnectorAddressChange[] = opts.addressChange
    ? [
        create(ConnectorAddressChangeSchema, {
          id: "addr_duet_demo",
          provider: "claude-duet",
          name: CONNECTOR_PLATFORMS["claude-duet"]!.name,
          url: `https://${DEMO_RELAY_HOST}${CONNECTOR_PLATFORMS["claude-duet"]!.path}`,
          previous: "brave-otter.trycloudflare.com",
          changedAt: timestampFromDate(new Date(opts.now().getTime() - 4 * 60_000)),
        }),
      ]
    : [];
  // What the made-up change means for Claude (DECISIONS 301): it has not reached Semper since the night before.
  const reach = changes.map((a) =>
    create(ConnectorReachSchema, {
      provider: a.provider,
      name: a.name,
      blocked: "address_changed",
      lastReachedAt: timestampFromDate(new Date(opts.now().getTime() - 13 * 3_600_000)),
      addressChangedAt: a.changedAt,
    }),
  );
  const listeners = new Set<() => void>();
  const dropChanges = (provider: string, id?: string) => {
    const before = changes.length;
    changes = changes.filter((a) => a.provider !== provider || (id !== undefined && a.id !== id));
    if (changes.length !== before) for (const l of [...listeners]) l();
  };
  const state = (provider: string): State => {
    if (!CONNECTOR_PLATFORMS[provider]) throw new ConnectError("pick Claude Duet, OpenAI dots, Meta Muse, Rakazo or another MCP agent", Code.InvalidArgument);
    let s = states.get(provider);
    if (!s) {
      // A platform with an agent in the night is on, with the connection you allowed three days ago.
      const back = CALLBACKS[provider];
      const on = opts.startsOn(provider) && opts.agents(provider).length > 0;
      s = { on, connections: on && back ? [{ id: `con_demo_${provider}`, ...back, createdAt: new Date(opts.now().getTime() - 3 * 24 * 3_600_000) }] : [] };
      states.set(provider, s);
    }
    return s;
  };
  const relayNow = (): ConnectorRelay =>
    create(ConnectorRelaySchema, {
      state: door === "relay" && anyOn() ? "ready" : "off",
      host: DEMO_RELAY_HOST,
      domain: DEMO_RELAY_DOMAIN,
    });
  /** Where the way stops, as the daemon says it (internal/daemon/connstop.go): the demo's address is always ready. */
  const stop = (provider: string, s: State) => {
    const p = CONNECTOR_PLATFORMS[provider]!;
    if (!s.on) return create(ConnectorStopSchema, { at: "off", words: `${p.name} is off. Turn it on to get its address.` });
    const who = provider === "mcp-agent" ? "Your agent's platform" : addedIn(provider);
    if (s.connections.length === 0) return create(ConnectorStopSchema, { at: "add", words: `${who} has not asked to connect yet. Add Semper there, then click Connect.` });
    return undefined;
  };
  const setup = (provider: string, funnel: boolean): ConnectorSetup => {
    const s = state(provider);
    const p = CONNECTOR_PLATFORMS[provider]!;
    return create(ConnectorSetupSchema, {
      provider,
      name: p.name,
      available: true,
      on: s.on,
      port: DEMO_PORT,
      funnelCommand: `tailscale funnel --bg ${DEMO_PORT}`,
      funnelOffCommand: "tailscale funnel --https=443 off",
      connectorUrl: door === "address" ? `${address}${p.path}` : `https://${door === "relay" ? DEMO_RELAY_HOST : DEMO_TAILNET}${p.path}`,
      publicDoor: door,
      relay: relayNow(),
      address,
      funnel: funnel ? create(ConnectorFunnelSchema, { installed: true, loggedIn: true, public: true, dnsName: DEMO_TAILNET }) : undefined,
      door: s.door ? create(ConnectorDoorCheckSchema, { ok: s.door.ok, words: s.door.words, at: timestampFromDate(s.door.at) }) : undefined,
      connections: s.connections.map((c) =>
        create(ConnectorConnectionSchema, { id: c.id, clientName: c.clientName, redirectHost: c.redirectHost, createdAt: timestampFromDate(c.createdAt) }),
      ),
      instructions: instructions(provider),
      openLabel: p.open?.label ?? "",
      openUrl: p.open?.href ?? "",
      wayBack: provider === "openai-dots" ? "events" : "pickup",
      agents: opts.agents(provider).map((k) => create(ConnectorAgentSchema, { key: k, botKey: `${provider}:${k}`, subscribed: provider === "openai-dots" })),
      demo: true,
      stop: stop(provider, s),
    });
  };
  const methods: ConnectorMethods = {
    async getConnectorSetup(req) {
      const provider = req.provider ?? "";
      if (req.checkDoor) {
        const s = state(provider);
        s.door = s.on
          ? { ok: true, words: "The demo's door answers. Nothing left this computer.", at: opts.now() }
          : { ok: false, words: `Turn ${CONNECTOR_PLATFORMS[provider]!.name} on first: the door is closed.`, at: opts.now() };
      }
      return create(GetConnectorSetupResponseSchema, { setup: setup(provider, req.checkFunnel ?? false) });
    },
    async turnOnConnector(req) {
      state(req.provider ?? "").on = true;
      return create(TurnOnConnectorResponseSchema, { setup: setup(req.provider ?? "", false) });
    },
    async turnOffConnector(req) {
      const s = state(req.provider ?? "");
      s.on = false;
      s.connections = [];
      dropChanges(req.provider ?? "");
      return create(TurnOffConnectorResponseSchema, { setup: setup(req.provider ?? "", false) });
    },
    async listConnectionRequests() {
      return create(ListConnectionRequestsResponseSchema, { requests: [], addressChanges: changes, reach });
    },
    async *watchConnectionRequests(_req, callOpts) {
      // Nothing ever asks in the demo; the made-up card goes when dismissed. Until the app stops listening.
      for (;;) {
        yield create(WatchConnectionRequestsResponseSchema, { requests: [], addressChanges: changes, reach });
        await new Promise<void>((resolve) => {
          const done = () => {
            listeners.delete(done);
            resolve();
          };
          if (callOpts?.signal?.aborted) return resolve();
          listeners.add(done);
          callOpts?.signal?.addEventListener("abort", done);
        });
        if (callOpts?.signal?.aborted) return;
      }
    },
    async dismissAddressChange(req) {
      state(req.provider ?? "");
      dropChanges(req.provider ?? "", req.id ?? "");
      return create(DismissAddressChangeResponseSchema, {});
    },
    async allowConnection(req) {
      state(req.provider ?? "");
      throw new ConnectError(GONE, Code.FailedPrecondition);
    },
    async denyConnection(req) {
      state(req.provider ?? "");
      throw new ConnectError(GONE, Code.FailedPrecondition);
    },
    async setConnectorDoor(req) {
      state(req.provider ?? "");
      // The demo runs no tunnel, as the daemon's demo (DECISIONS 282).
      if (req.door === "tunnel") throw new ConnectError("This Semper cannot run a Cloudflare tunnel. Use your own Funnel or your own address.", Code.FailedPrecondition);
      if (req.door !== "relay" && req.door !== "funnel" && req.door !== "address") throw new ConnectError("pick relay, funnel, address or tunnel", Code.InvalidArgument);
      if (req.door === "address") {
        const a = normalizeAddress(req.address ?? "");
        if (!a) throw new ConnectError(ADDRESS_WORDS, Code.InvalidArgument);
        address = a;
      }
      door = req.door;
      for (const s of states.values()) s.door = undefined;
      return create(SetConnectorDoorResponseSchema, { setup: setup(req.provider ?? "", false) });
    },
    async getCloudflared() {
      throw new ConnectError("This Semper does not run a Cloudflare tunnel, so it needs no cloudflared.", Code.FailedPrecondition);
    },
    async revokeConnectorConnection(req) {
      const s = state(req.provider ?? "");
      s.connections = req.connectionId ? s.connections.filter((c) => c.id !== req.connectionId) : [];
      return create(RevokeConnectorConnectionResponseSchema, { setup: setup(req.provider ?? "", false) });
    },
  };
  const providers = () =>
    Object.keys(CONNECTOR_PLATFORMS)
      .filter((id) => state(id).on)
      .map((id) => {
        const at = timestampFromDate(new Date(opts.now().getTime() - 4_000));
        return create(ProviderStatusSchema, {
          provider: id,
          health: ProviderHealth.OK,
          lastPollAt: at,
          lastOkAt: at,
          credentialSource: "oauth",
          address: setup(id, false).connectorUrl,
        });
      });
  return { methods, providers, relay: () => ({ relay: relayNow(), door, address }) };
}
