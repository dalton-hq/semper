import { describe, expect, it } from "vitest";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import {
  ConnectorAgentSchema,
  ConnectorConnectionSchema,
  ConnectorStopSchema,
  ConnectorReachSchema,
  ConnectorRelaySchema,
  ConnectorSetupSchema,
  ConnectorTunnelSchema,
  ProviderHealth,
  ProviderStatusSchema,
  ProviderStopSchema,
} from "../gen/semper/v1/semper_pb";
import {
  ADDRESS_LINE,
  SHARED_LINE,
  CONNECTOR_PLATFORMS,
  OTHER_WAYS,
  OWN_ADDRESS,
  TUNNEL_LINE,
  addressCommand,
  connectorAddLinks,
  connectorSettings,
  connectorConnection,
  connectorDoor,
  connectorPlace,
  connectorMessage,
  connectorSteps,
  inAppLine,
  isConnectorProvider,
  minutesLeft,
  relayLight,
  tunnelLight,
  wayBackLine,
  runNote,
  askingNote,
  nothingAsked,
  remoteLines,
  stepAt,
  stopAt,
  watchMessage,
} from "./connector";
import { reachLine } from "./reach";
import { connectorRefetch } from "./data";
import { handoffFor } from "./handoff";
import { composerLine, isReported } from "./official";
import { providerName } from "./proto";
import { platformFor } from "./connections";

const setup = (over: MessageInitShape<typeof ConnectorSetupSchema> = {}) =>
  create(ConnectorSetupSchema, { provider: "claude-duet", name: "Claude Duet", available: true, ...over });

describe("the connector's platforms (DECISIONS 198)", () => {
  it("names each the way the daemon does, as a reported provider with its own tile", () => {
    expect(Object.keys(CONNECTOR_PLATFORMS)).toEqual(["claude-duet", "openai-dots", "meta-muse", "rakazo", "mcp-agent"]);
    for (const p of Object.keys(CONNECTOR_PLATFORMS)) {
      expect(isConnectorProvider(p)).toBe(true);
      expect(isReported(p)).toBe(true);
      expect(platformFor(p)?.provider).toBe(p);
    }
    expect(isConnectorProvider("grokbot-official")).toBe(false);
    expect([providerName("claude-duet"), providerName("openai-dots"), providerName("meta-muse"), providerName("rakazo"), providerName("mcp-agent")]).toEqual([
      "Claude Duet",
      "OpenAI dots",
      "Meta Muse",
      "Rakazo",
      "MCP agent",
    ]);
  });

  it("opens Duet and ChatGPT at their own addresses, and nothing for Rakazo, which has no one address, or another MCP agent (DECISIONS 202, 336)", () => {
    expect(handoffFor("claude-duet:planner", "planner", "ask_1")).toEqual({ provider: "claude-duet", label: "Open in Duet", href: "https://claude.ai/duet" });
    expect(handoffFor("openai-dots:scout", "scout")).toEqual({ provider: "openai-dots", label: "Open in ChatGPT", href: "https://chatgpt.com/" });
    expect(handoffFor("meta-muse:errands", "errands", "ask_1")).toEqual({ provider: "meta-muse", label: "Open in Muse", href: "https://muse.ai/" });
    expect(handoffFor("rakazo:mailroom", "mailroom", "ask_1")).toBeUndefined();
    expect(handoffFor("mcp-agent:bot", "bot")).toBeUndefined();
  });

  it("says an ask waits in the agent's own app only when the agent said so", () => {
    const inApp = [{ key: "in_app", value: "yes" }];
    expect(inAppLine("claude-duet", inApp)).toBe("This waits for you in Claude Duet. Approve it there: Semper cannot.");
    expect(inAppLine("openai-dots", inApp)).toContain("ChatGPT");
    expect(inAppLine("meta-muse", inApp)).toBe("This waits for you in Muse. Approve it there: Semper cannot.");
    expect(inAppLine("rakazo", inApp)).toBe("This waits for you in Rakazo. Approve it there: Semper cannot.");
    expect(inAppLine("claude-duet", [{ key: "urgency", value: "high" }])).toBeUndefined();
    expect(inAppLine("mcp-agent", inApp)).toBeUndefined();
    expect(inAppLine("grokbot-official", inApp)).toBeUndefined();
  });

  it("tells the composer how words reach the agent", () => {
    expect(composerLine("events", "scout")).toBe("Waits in Semper. Semper wakes scout to pick it up.");
    expect(composerLine("pickup", "planner")).toBe("Waits in Semper until planner checks in.");
    expect(wayBackLine({ wayBack: "events", name: "OpenAI dots" })).toMatch(/carries no words/);
    expect(wayBackLine({ wayBack: "pickup", name: "Claude Duet" })).toBe("Your words wait in Semper until the agent next checks in, or until you tell it to check Semper.");
  });

  it("gives Muse and Rakazo one message that connects them and goes on to the first check-in (DECISIONS 303, 389)", () => {
    for (const [p, wants] of [
      ["meta-muse", ["custom connector named Semper", "Streamable HTTP", "OAuth", "no client ID"]],
      ["rakazo", ["remote MCP server, named Semper", "OAuth", "connection card", "no key", "answers_waiting", "every 5 minutes"]],
    ] as const) {
      const text = connectorMessage(p, "https://calm-heron.trycloudflare.com/mcp/x")!;
      for (const want of ["https://calm-heron.trycloudflare.com/mcp/x", "I allow the connection in Semper", "Once it is connected: check in with Semper", "ask me one question", ...wants]) expect(text).toContain(want);
      expect(text).not.toMatch(/\u2014/);
    }
    for (const p of ["claude-duet", "openai-dots", "mcp-agent"]) expect(connectorMessage(p, "https://x.example/mcp")).toBeUndefined();
  });

  it("says what a platform asks before a tool runs, and how to stop that where its docs say so", () => {
    for (const p of ["claude-duet", "meta-muse", "rakazo"]) expect(runNote(p)).toMatch(/Allow it there, or the run waits\.$/);
    expect(askingNote("claude-duet")!.text).toContain("pick Always allow");
    expect(askingNote("claude-duet")!.text).toContain("that covers every connector, for the whole team");
    expect(askingNote("rakazo")!.text).toContain("set Semper's tools to Allow");
    for (const p of ["openai-dots", "mcp-agent"]) expect(runNote(p) ?? askingNote(p)).toBeUndefined();
  });

  it("says where to look when nothing came, for every platform", () => {
    for (const p of Object.keys(CONNECTOR_PLATFORMS)) {
      expect(nothingAsked(p).length).toBeGreaterThan(20);
      expect(nothingAsked(p)).not.toMatch(/\u2014/);
    }
    expect(nothingAsked("mcp-agent")).toContain("codex mcp login semper");
  });

  it("has one line for a coding agent on another computer, by its address (DECISIONS 389)", () => {
    expect(remoteLines("https://x.example/mcp/other").map((l) => l.line)).toEqual([
      "claude mcp add -s user --transport http semper https://x.example/mcp/other && claude mcp login semper",
      "codex mcp add semper --url https://x.example/mcp/other",
    ]);
  });

  it("keeps Rakazo's form, in its own words, and what your own Rakazo needs (DECISIONS 336)", () => {
    expect(connectorPlace("rakazo")).toEqual({
      where: "In Rakazo, choose Connect apps at the bottom of the sidebar. In Integrations, choose the +, then MCP server.",
      then: "Pick OAuth, and which spaces and bots can use it. Then choose Save and sign in: there is no key to paste.",
      self: "If you run Rakazo yourself, it needs no setting for this: Semper's address is a public https one. Open Rakazo at the address its WEB_ORIGIN names, or the sign-in cannot come back to it.",
    });
    for (const p of ["claude-duet", "openai-dots", "meta-muse", "mcp-agent"]) expect(connectorPlace(p)).toBeUndefined();
  });

  it("gives a Rakazo bot a message that makes it watch for what you write, and no other platform one (DECISIONS 337)", () => {
    const text = watchMessage("rakazo")!;
    for (const want of ["answers_waiting", "agent", "every 5 minutes", "semper_answers", "semper_report"]) expect(text).toContain(want);
    expect(text).not.toMatch(/\u2014/);
    for (const p of ["claude-duet", "openai-dots", "meta-muse", "mcp-agent"]) expect(watchMessage(p)).toBeUndefined();
  });

  it("has three numbered steps: the address, adding and allowing it, and the first words (DECISIONS 388)", () => {
    const duet = connectorSteps(CONNECTOR_PLATFORMS["claude-duet"]!);
    expect(duet.map((s) => s.id)).toEqual(["address", "add", "hello"]);
    expect(duet.map((s) => s.title)).toEqual(["Your address", "Add Semper in Claude, then allow it here", "Say hello to your agent"]);
    expect(connectorSteps(CONNECTOR_PLATFORMS["claude-duet"]!, "funnel").map((s) => s.id)).toEqual(["funnel", "add", "hello"]);
    expect(connectorSteps(CONNECTOR_PLATFORMS["mcp-agent"]!)[1]!.title).toBe("Add Semper in your agent, then allow it here");
  });

  it("opens the step where the way stops, and none once an agent reports (DECISIONS 388)", () => {
    const steps = { off: 0, called: 0, switched_off: 0, door: 0, address: 0, add: 1, allow: 1, checkin: 2, refused: 2 } as const;
    for (const [at, n] of Object.entries(steps)) expect(stepAt(stopAt(setup({ on: true, stop: create(ConnectorStopSchema, { at }) })))).toBe(n);
    // A daemon that does not say where is read from the rest of its answer.
    const conn = [create(ConnectorConnectionSchema, { id: "g1" })];
    expect(stopAt(setup({ on: false }))).toBe("off");
    expect(stopAt(setup({ on: true }))).toBe("add");
    expect(stopAt(setup({ on: true, connections: conn }))).toBe("checkin");
    expect(stepAt(stopAt(setup({ on: true, connections: conn, agents: [create(ConnectorAgentSchema, { key: "a" })] })))).toBe(3);
  });

  it("counts the code's minutes up, never below zero", () => {
    const now = new Date("2026-12-13T09:00:00Z");
    expect(minutesLeft(new Date("2026-12-13T09:09:01Z"), now)).toBe(10);
    expect(minutesLeft(new Date("2026-12-13T08:59:00Z"), now)).toBe(0);
    expect(minutesLeft(undefined, now)).toBe(0);
  });
});

describe("the Semper relay (DECISIONS 228)", () => {
  it("is the door unless the daemon says Funnel, or names none", () => {
    expect(connectorDoor({ publicDoor: "relay" })).toBe("relay");
    expect(connectorDoor({ publicDoor: "funnel" })).toBe("funnel");
    expect(connectorDoor({ publicDoor: "" })).toBe("funnel");
  });

  it("draws the address as a light: ready, getting it, why not, or off", () => {
    const relay = (state: string, words = "") => create(ConnectorRelaySchema, { state, words, host: "abcdefghijklmnopqrst.relay.example", domain: "relay.example" });
    expect(relayLight(relay("ready"), "Claude Duet")).toEqual({ light: "ran", words: "Your address is ready." });
    expect(relayLight(relay("connecting"), "Claude Duet")).toEqual({ light: "working", words: "Getting your address..." });
    expect(relayLight(relay("degraded", "Let's Encrypt has not issued this address's certificate yet."), "Claude Duet")).toEqual({
      light: "failed",
      words: "Let's Encrypt has not issued this address's certificate yet.",
    });
    expect(relayLight(relay("degraded"), "Claude Duet").words).toMatch(/does not answer/);
    expect(relayLight(relay("off"), "Claude Duet")).toEqual({ light: "quiet", words: "Off. Turn on Claude Duet and Semper opens your address." });
    expect(relayLight(undefined, "OpenAI dots").light).toBe("quiet");
  });

  it("puts the address's trouble on the platform's row", () => {
    const connected = { on: true, publicDoor: "relay", connections: [create(ConnectorConnectionSchema, { id: "g1" })] };
    const degraded = setup({ ...connected, relay: create(ConnectorRelaySchema, { state: "degraded", words: "The Semper relay turned this address off." }) });
    expect(connectorConnection(degraded, undefined, 1)).toMatchObject({ light: "failed", state: "No address", line: "The Semper relay turned this address off." });
    const connecting = setup({ ...connected, relay: create(ConnectorRelaySchema, { state: "connecting" }) });
    expect(connectorConnection(connecting, undefined, 1)).toMatchObject({ light: "working", state: "Getting its address" });
    const ready = setup({ ...connected, relay: create(ConnectorRelaySchema, { state: "ready" }) });
    expect(connectorConnection(ready, undefined, 1)).toMatchObject({ light: "ran", line: "1 agent reports to Semper." });
    // With the person's own Funnel, the relay says nothing.
    const funnel = setup({ ...connected, publicDoor: "funnel", relay: create(ConnectorRelaySchema, { state: "off" }) });
    expect(connectorConnection(funnel, undefined, 1)).toMatchObject({ light: "ran" });
  });
});

describe("your own address (DECISIONS 281)", () => {
  it("is a door of its own when the daemon says so", () => {
    expect(connectorDoor({ publicDoor: "address" })).toBe("address");
  });

  it("opens the door with your own address first, then the same two steps", () => {
    const steps = connectorSteps(CONNECTOR_PLATFORMS["claude-duet"]!, "address");
    expect(steps.map((s) => s.id)).toEqual(["own", "add", "hello"]);
    expect(steps[0]!.title).toBe("Open the door with your own address");
  });

  it("shows a quick tunnel to the door's own port, and says plainly what the tunnel can read", () => {
    expect(addressCommand(7725)).toBe("cloudflared tunnel --url http://127.0.0.1:7725");
    expect(addressCommand(17725)).toBe("cloudflared tunnel --url http://127.0.0.1:17725");
    expect(ADDRESS_LINE).toBe("Whatever runs the tunnel can read what passes through it. Semper runs nothing for you.");
    expect(OWN_ADDRESS).toBe("Use another address (for testing)");
    for (const words of [ADDRESS_LINE, OWN_ADDRESS, SHARED_LINE]) expect(words).not.toMatch(/\u2014/);
  });

  it("puts nothing about the relay on the platform's row while the door is your own address", () => {
    const connected = { on: true, publicDoor: "address", address: "https://brave-otter.trycloudflare.com", connections: [create(ConnectorConnectionSchema, { id: "g1" })] };
    const own = setup({ ...connected, relay: create(ConnectorRelaySchema, { state: "off" }) });
    expect(connectorConnection(own, undefined, 1)).toMatchObject({ light: "ran", line: "1 agent reports to Semper." });
  });
});

describe("Semper's own Cloudflare tunnel (DECISIONS 282)", () => {
  const tunnel = (state: string, over: MessageInitShape<typeof ConnectorTunnelSchema> = {}) =>
    create(ConnectorTunnelSchema, { state, host: "brave-otter.trycloudflare.com", ...over });
  const at = new Date("2026-12-14T09:00:00Z");

  it("is a door of its own, whose first step is your address", () => {
    expect(connectorDoor({ publicDoor: "tunnel" })).toBe("tunnel");
    const steps = connectorSteps(CONNECTOR_PLATFORMS["claude-duet"]!, "tunnel");
    expect(steps.map((s) => s.id)).toEqual(["tunnel", "add", "hello"]);
    expect(steps[0]!.title).toBe("Your address");
  });

  it("says plainly what Cloudflare can read, and keeps the other doors under one quiet disclosure", () => {
    expect(TUNNEL_LINE).toBe("Cloudflare carries this address and can read what passes through it.");
    expect(OTHER_WAYS).toBe("Other ways in");
    for (const words of [TUNNEL_LINE, OTHER_WAYS]) expect(words).not.toMatch(/\u2014/);
  });

  it("opens Claude's connectors for Duet and ChatGPT's plugins for dots, and no page Semper could not confirm for the others", () => {
    expect(connectorSettings("claude-duet")).toEqual({ label: "Open Claude's connectors", href: "https://claude.ai/customize/connectors" });
    expect(connectorSettings("openai-dots")).toEqual({ label: "Open ChatGPT's plugins", href: "https://chatgpt.com/plugins" });
    expect(connectorSettings("meta-muse")).toBeUndefined();
    expect(connectorSettings("rakazo")).toBeUndefined();
    expect(connectorSettings("mcp-agent")).toBeUndefined();
  });

  it("opens Claude's own window with Semper's name and address filled in, for one person and for a team (DECISIONS 329)", () => {
    const links = connectorAddLinks("claude-duet", "https://calm-heron.trycloudflare.com/mcp/duet")!;
    const own = new URL(links.own.href);
    expect(own.origin + own.pathname).toBe("https://claude.ai/customize/connectors");
    expect(Object.fromEntries(own.searchParams)).toEqual({
      modal: "add-custom-connector",
      connectorName: "Semper",
      connectorUrl: "https://calm-heron.trycloudflare.com/mcp/duet",
    });
    expect(links.own.href).toContain("connectorUrl=https%3A%2F%2Fcalm-heron.trycloudflare.com%2Fmcp%2Fduet");
    const team = new URL(links.team.href);
    expect(team.origin + team.pathname).toBe("https://claude.ai/admin-settings/connectors");
    expect(team.search).toBe(own.search);
  });

  it("gives no link without a real address, or for a platform that documents none (DECISIONS 329)", () => {
    expect(connectorAddLinks("claude-duet", "")).toBeUndefined();
    expect(connectorAddLinks("claude-duet", "https://<this Mac's tailnet name>/mcp/duet")).toBeUndefined();
    expect(connectorAddLinks("claude-duet", "http://127.0.0.1:7725/mcp/duet")).toBeUndefined();
    for (const p of ["openai-dots", "meta-muse", "rakazo", "mcp-agent"]) expect(connectorAddLinks(p, "https://calm-heron.trycloudflare.com/mcp/dots")).toBeUndefined();
  });

  it("draws the address as a light: working while it comes, ready, needs you when it changed or cloudflared is missing", () => {
    expect(tunnelLight(tunnel("starting", { words: "Getting your address..." }), "Claude Duet", at)).toEqual({ light: "working", words: "Getting your address..." });
    expect(tunnelLight(tunnel("downloading", { words: "Getting cloudflared from GitHub..." }), "Claude Duet", at)).toEqual({
      light: "working",
      words: "Getting cloudflared from GitHub...",
    });
    expect(tunnelLight(tunnel("ready"), "Claude Duet", at)).toEqual({ light: "ran", words: "Your address is ready." });
    const changed = "Claude Duet's address changed. Give Claude the new one.";
    expect(tunnelLight(tunnel("changed", { words: changed }), "Claude Duet", at)).toEqual({ light: "needs", words: changed });
    const missing = "Semper needs cloudflared, Cloudflare's free tunnel program, to open your address.";
    expect(tunnelLight(tunnel("missing", { words: missing }), "Claude Duet", at)).toEqual({ light: "needs", words: missing });
    expect(tunnelLight(tunnel("degraded", { words: "cloudflared stopped. Semper tries again in 2 min." }), "Claude Duet", at)).toEqual({
      light: "failed",
      words: "cloudflared stopped. Semper tries again in 2 min.",
    });
    const lost = "The tunnel lost its connection. Semper waits for it to come back.";
    expect(tunnelLight(tunnel("reconnecting", { words: lost }), "Claude Duet", at)).toEqual({ light: "failed", words: lost });
    expect(tunnelLight(tunnel("reconnecting"), "Claude Duet", at)).toEqual({ light: "failed", words: lost });
    expect(tunnelLight(tunnel("off"), "Claude Duet", at)).toEqual({ light: "quiet", words: "Off. Turn on Claude Duet and Semper opens your address." });
    expect(tunnelLight(undefined, "OpenAI dots", at).light).toBe("quiet");
  });

  it("counts Cloudflare's wait down on the working light, never below a minute", () => {
    const busy = (ms: number) => tunnel("busy", { words: "Cloudflare is busy. Semper tries again in 2 min.", retryAt: timestampFromDate(new Date(at.getTime() + ms)) });
    expect(tunnelLight(busy(30_000), "Claude Duet", at)).toEqual({ light: "working", words: "Cloudflare is busy. Semper tries again in 1 min." });
    expect(tunnelLight(busy(90_000), "Claude Duet", at).words).toBe("Cloudflare is busy. Semper tries again in 2 min.");
    expect(tunnelLight(busy(-5_000), "Claude Duet", at).words).toBe("Cloudflare is busy. Semper tries again in 1 min.");
  });

  it("puts the tunnel's state on the platform's row", () => {
    const connected = { on: true, publicDoor: "tunnel", connections: [create(ConnectorConnectionSchema, { id: "g1" })] };
    const changed = "Claude Duet's address changed. Give Claude the new one.";
    expect(connectorConnection(setup({ ...connected, tunnel: tunnel("changed", { words: changed }) }), undefined, 1)).toMatchObject({
      light: "needs",
      state: "Address changed",
      line: changed,
    });
    expect(connectorConnection(setup({ ...connected, tunnel: tunnel("missing", { words: "Semper needs cloudflared." }) }), undefined, 1)).toMatchObject({
      light: "needs",
      state: "Needs cloudflared",
    });
    expect(connectorConnection(setup({ ...connected, tunnel: tunnel("starting") }), undefined, 1)).toMatchObject({ light: "working", state: "Getting its address" });
    expect(connectorConnection(setup({ ...connected, tunnel: tunnel("busy") }), undefined, 1)).toMatchObject({ light: "working", state: "Getting its address" });
    expect(connectorConnection(setup({ ...connected, tunnel: tunnel("degraded", { words: "cloudflared stopped." }) }), undefined, 1)).toMatchObject({
      light: "failed",
      state: "No address",
      line: "cloudflared stopped.",
    });
    const lost = "The tunnel lost its connection. Semper waits for it to come back.";
    expect(connectorConnection(setup({ ...connected, tunnel: tunnel("reconnecting", { words: lost }) }), undefined, 1)).toMatchObject({
      light: "failed",
      state: "Reconnecting",
      line: lost,
    });
    expect(connectorConnection(setup({ ...connected, tunnel: tunnel("ready") }), undefined, 1)).toMatchObject({ light: "ran", line: "1 agent reports to Semper." });
    // Another door: the tunnel says nothing.
    expect(connectorConnection(setup({ ...connected, publicDoor: "relay", tunnel: tunnel("off") }), undefined, 1)).toMatchObject({ light: "ran" });
  });
});

describe("connectorConnection", () => {
  it("draws each state as a light with what to do next", () => {
    expect(connectorConnection(undefined, undefined, 0)).toMatchObject({ light: "quiet", state: "Not checked yet" });
    expect(connectorConnection(setup({ available: false, whyNot: "Not on this computer." }), undefined, 0)).toMatchObject({ state: "Not here", action: { kind: "none" } });
    expect(connectorConnection(setup(), undefined, 0)).toMatchObject({ light: "quiet", state: "Off", action: { kind: "guide", label: "Set up" } });
    expect(connectorConnection(setup({ on: true }), undefined, 0)).toMatchObject({ light: "needs", state: "Waiting for you" });
    expect(connectorConnection(setup({ on: true, listenError: "Port 7725 is taken." }), undefined, 0)).toMatchObject({ light: "failed", state: "Door closed" });
    const connected = setup({ on: true, connections: [create(ConnectorConnectionSchema, { id: "g1" })] });
    expect(connectorConnection(connected, undefined, 0)).toMatchObject({ light: "ran", line: "Connected. No agent has reported yet." });
    expect(connectorConnection(connected, undefined, 2).line).toBe("2 agents report to Semper.");
  });

  it("says when the Semper team switched a platform off (DECISIONS 181)", () => {
    const status = create(ProviderStatusSchema, {
      provider: "openai-dots",
      health: ProviderHealth.STOPPED,
      reason: "remote",
      stops: [create(ProviderStopSchema, { scope: "all", message: "events misfire." })],
    });
    const v = connectorConnection(setup({ provider: "openai-dots", name: "OpenAI dots", on: true }), status, 1);
    expect(v).toMatchObject({ light: "failed", state: "Switched off" });
    expect(v.line).toBe("The Semper team switched OpenAI dots off for every Semper: events misfire. It comes back when a newer release says so.");
  });
});

describe("connectorRefetch: how often a setup reads again by itself", () => {
  const at = (publicDoor: string, state?: string) => ({ publicDoor, tunnel: state ? { state } : undefined });

  it("reads every 2 s while Semper's tunnel downloads, starts, waits for Cloudflare or reconnects, so the light moves", () => {
    for (const state of ["downloading", "starting", "busy", "reconnecting"]) expect(connectorRefetch(at("tunnel", state))).toBe(2_000);
  });

  it("reads every 30 s while the tunnel has an address, so a new address shows", () => {
    for (const state of ["ready", "changed", "degraded"]) expect(connectorRefetch(at("tunnel", state))).toBe(30_000);
  });

  it("does not read by itself otherwise: a request to connect comes through its own feed (DECISIONS 283)", () => {
    expect(connectorRefetch(at("relay"))).toBe(false);
    expect(connectorRefetch(at("tunnel", "off"))).toBe(false);
    expect(connectorRefetch(at("relay", "busy"))).toBe(false); // another door: the tunnel is not running
    expect(connectorRefetch(undefined)).toBe(false);
  });
});

describe("a platform that is on but no longer comes (DECISIONS 324)", () => {
  const now = new Date("2026-12-26T09:00:00Z");
  const on = setup({ on: true, publicDoor: "address", connections: [create(ConnectorConnectionSchema, { id: "g1" })] });
  const reach = (lastReachedAt: string, over = {}) =>
    reachLine(create(ConnectorReachSchema, { provider: "claude-duet", lastReachedAt: timestampFromDate(new Date(lastReachedAt)), ...over }), now);

  it("says when it last reached Semper, and is bright only when that was lately", () => {
    expect(connectorConnection(on, undefined, 1, reach("2026-12-26T08:58:00Z"))).toMatchObject({
      light: "ran",
      state: "On",
      line: "1 agent reports to Semper. Claude last reached Semper 2 min ago.",
    });
    const old = connectorConnection(on, undefined, 1, reach("2026-12-15T09:00:00Z"));
    expect(old.light).toBe("quiet");
    expect(old.line).toMatch(/^1 agent reports to Semper\. Claude last reached Semper .+\.$/);
  });

  it("says what stops it", () => {
    expect(connectorConnection(on, undefined, 1, reach("2026-12-15T09:00:00Z", { blocked: "no_connection" }))).toMatchObject({ light: "needs" });
    expect(connectorConnection(on, undefined, 1, reach("2026-12-15T09:00:00Z", { blocked: "door_closed" })).line).toContain("Semper's address does not answer now");
  });
});
