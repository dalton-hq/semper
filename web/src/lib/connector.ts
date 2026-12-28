// The Semper connector (DECISIONS 198 to 203): Claude Duet, OpenAI dots, Meta
// Muse, Rakazo and any other MCP agent report to Semper through the same door as Grok Bot's
// official mode, reached through the Semper relay by default, the person's
// own Tailscale Funnel (DECISIONS 228) or, for testing, an https address the
// person gives, such as a tunnel they run (281); while the relay is not live,
// through a Cloudflare tunnel Semper runs itself (282). They sign in with
// OAuth after the person approves each connection in Semper. Pure: the words
// and rules the screens share.
import { ProviderHealth, type ConnectorRelay, type ConnectorSetup, type ConnectorTunnel, type ProviderStatus } from "../gen/semper/v1/semper_pb";
import { toDate } from "./proto";
import type { ConnectionView } from "./connections";
import type { ReachView } from "./reach";
import type { LightState } from "./lights";

/** One platform the connector serves, as the daemon names it (internal/provider/connector). */
export interface ConnectorPlatform {
  provider: string;
  name: string;
  /** The agent's own app, where its own approvals stay. Empty for another MCP agent. */
  app: string;
  /** Its path on the door. */
  path: string;
  open?: { label: string; href: string };
}

/** The platforms, by provider. The addresses are the ones the platforms document. */
export const CONNECTOR_PLATFORMS: Record<string, ConnectorPlatform> = {
  "claude-duet": { provider: "claude-duet", name: "Claude Duet", app: "Claude Duet", path: "/mcp/duet", open: { label: "Open in Duet", href: "https://claude.ai/duet" } },
  "openai-dots": { provider: "openai-dots", name: "OpenAI dots", app: "ChatGPT", path: "/mcp/dots", open: { label: "Open in ChatGPT", href: "https://chatgpt.com/" } },
  "meta-muse": { provider: "meta-muse", name: "Meta Muse", app: "Muse", path: "/mcp/muse", open: { label: "Open in Muse", href: "https://muse.ai/" } },
  // Its address is wherever the person runs it, so there is none to open (DECISIONS 336).
  rakazo: { provider: "rakazo", name: "Rakazo", app: "Rakazo", path: "/mcp/rakazo" },
  "mcp-agent": { provider: "mcp-agent", name: "Another MCP agent", app: "", path: "/mcp/other" },
};

/** True for an agent that reports through the connector with OAuth. */
export function isConnectorProvider(provider: string): boolean {
  return provider in CONNECTOR_PLATFORMS;
}

/** The detail an ask carries when the agent waits for an approval in its own app (the daemon's normalize.DetailInApp). */
export const DETAIL_IN_APP = "in_app";

/** The line an ask shows when it waits in the agent's own app, or undefined. */
export function inAppLine(provider: string, details: readonly { key: string; value: string }[] | undefined): string | undefined {
  const p = CONNECTOR_PLATFORMS[provider];
  if (!p?.app || !details?.some((d) => d.key === DETAIL_IN_APP && d.value === "yes")) return undefined;
  return `This waits for you in ${p.app}. Approve it there: Semper cannot.`;
}

export interface ConnectorStep {
  id: "address" | "tunnel" | "funnel" | "own" | "add" | "hello";
  title: string;
}

/** Where the way from a platform to Semper stops, as the daemon says it (ConnectorStop, DECISIONS 388). Empty: an agent reports. */
export type StopAt = "off" | "called" | "switched_off" | "door" | "address" | "add" | "allow" | "checkin" | "refused" | "";

type Stopping = Pick<ConnectorSetup, "stop" | "on"> & { connections: readonly unknown[]; agents: readonly unknown[] };

/** Where it stops. A daemon that does not say is read from what it does say. */
export function stopAt(st: Stopping): StopAt {
  if (st.stop) return st.stop.at as StopAt;
  if (!st.on) return "off";
  if (st.connections.length === 0) return "add";
  return st.agents.length === 0 ? "checkin" : "";
}

/** The step that is open: 0 the address, 1 adding and allowing it, 2 the first check-in, 3 when all are done. */
export function stepAt(at: StopAt): 0 | 1 | 2 | 3 {
  if (at === "") return 3;
  if (at === "add" || at === "allow") return 1;
  return at === "checkin" || at === "refused" ? 2 : 0;
}

/**
 * The public door: the Semper relay, the person's own Funnel (DECISIONS 228),
 * the person's own address (281), or Semper's own Cloudflare tunnel (282).
 */
export type ConnectorDoor = "relay" | "funnel" | "address" | "tunnel";

/** The door a setup uses. An older daemon names none: its door is Funnel. */
export function connectorDoor(setup: Pick<ConnectorSetup, "publicDoor">): ConnectorDoor {
  if (setup.publicDoor === "relay" || setup.publicDoor === "address" || setup.publicDoor === "tunnel") return setup.publicDoor;
  return "funnel";
}

const FIRST_STEP: Record<ConnectorDoor, ConnectorStep> = {
  relay: { id: "address", title: "Your address" },
  tunnel: { id: "tunnel", title: "Your address" },
  funnel: { id: "funnel", title: "Open the door with your Tailscale Funnel" },
  address: { id: "own", title: "Open the door with your own address" },
};

/** Where the person adds Semper, in a step's title. */
const ADDED_WHERE: Record<string, string> = { "claude-duet": "Claude", "openai-dots": "ChatGPT", "meta-muse": "Muse", rakazo: "Rakazo" };

/** The setup sheet's numbered steps, in order (DESIGN 7.13): one is open at a time (DECISIONS 388). */
export function connectorSteps(p: ConnectorPlatform, door: ConnectorDoor = "relay"): readonly ConnectorStep[] {
  return [
    FIRST_STEP[door],
    { id: "add", title: `Add Semper in ${ADDED_WHERE[p.provider] ?? "your agent"}, then allow it here` },
    { id: "hello", title: "Say hello to your agent" },
  ];
}

/** The last step's words (DECISIONS 284): the agent names itself, so a second one needs nothing. */
export const NAME_LINE = "Each agent picks a short name for itself, so a second agent needs only the same words.";

/** The quiet disclosure that keeps the text to paste, for a platform that does not pass the connector's instructions on. */
export const NO_CHECK_IN = "If your agent does not check in";

/**
 * Where the person adds a custom connector, when the platform documents the
 * page: Claude's and ChatGPT's (https://developers.openai.com/api/docs/guides/custom-mcp-server,
 * read 2026-12-28, DECISIONS 389). Muse and Rakazo add one from the chat, and
 * another MCP agent has no page Semper knows.
 */
export function connectorSettings(provider: string): { label: string; href: string } | undefined {
  if (provider === "claude-duet") return { label: "Open Claude's connectors", href: "https://claude.ai/customize/connectors" };
  if (provider === "openai-dots") return { label: "Open ChatGPT's plugins", href: "https://chatgpt.com/plugins" };
  return undefined;
}

/** The two links that open Claude's "Add custom connector" window filled in. */
export interface ConnectorAddLinks {
  /** For a person's own Claude. */
  own: { label: string; href: string };
  /** For an owner of a Team or Enterprise plan, who adds it for everyone. */
  team: { label: string; href: string };
}

/**
 * Claude's own window for a custom connector, with Semper's name and address
 * filled in (DECISIONS 329). Claude documents these links and adds nothing
 * until the person confirms:
 * https://claude.com/docs/connectors/building/directory-vs-custom.
 * Undefined until there is a real https address, and for a platform that
 * documents no such link.
 */
export function connectorAddLinks(provider: string, url: string): ConnectorAddLinks | undefined {
  if (provider !== "claude-duet" || !url.startsWith("https://") || url.includes("<")) return undefined;
  const query = `modal=add-custom-connector&connectorName=Semper&connectorUrl=${encodeURIComponent(url)}`;
  return {
    own: { label: "Add Semper to Claude", href: `https://claude.ai/customize/connectors?${query}` },
    team: { label: "Add it for the team", href: `https://claude.ai/admin-settings/connectors?${query}` },
  };
}

/** What to say to an agent that has Semper's tools, for its first word: the daemon's localbot.FirstWords. */
export const FIRST_WORDS = "Check in with Semper, report what you are working on, and ask me one question there.";

const THEN_HELLO = `Once it is connected: ${FIRST_WORDS[0]!.toLowerCase()}${FIRST_WORDS.slice(1)}`;

/**
 * What the person sends the agent to add the connector, when that is done in
 * its chat: Muse's (DECISIONS 303), and Rakazo's, whose docs say to give a bot
 * a remote MCP server's address and that it shows a connection card
 * (https://rakazo.com/docs/integrations/, DECISIONS 389). The same message
 * goes on to the first check-in, so there is nothing to send after Allow.
 * Undefined for a platform with a form.
 */
export function connectorMessage(provider: string, url: string): string | undefined {
  if (provider === "meta-muse") {
    return (
      `Create a custom connector named Semper for this remote MCP server: ${url}\n` +
      "Use Streamable HTTP with OAuth. The server registers you by itself, so there is no client ID, secret or key for me to give you. " +
      `Start the sign-in and give me its link. I allow the connection in Semper.\n${THEN_HELLO}`
    );
  }
  if (provider === "rakazo") {
    return (
      `Connect yourself to this remote MCP server, named Semper: ${url}\n` +
      "It uses OAuth and registers you by itself, so there is no key for me to give you. Show me its connection card. I allow the connection in Semper.\n" +
      `${THEN_HELLO}\n${watchMessage(provider)!.replace("Make a routine", "Then make a routine")}`
    );
  }
  return undefined;
}

/**
 * One command that adds Semper to a coding agent on another computer, by its
 * address, and starts the sign-in: from Claude Code's and Codex's own docs
 * (DECISIONS 389). On this computer it needs no address: semper connect.
 */
export function remoteLines(url: string): readonly { id: string; label: string; line: string }[] {
  return [
    { id: "claude", label: "Claude Code", line: `claude mcp add -s user --transport http semper ${url} && claude mcp login semper` },
    { id: "codex", label: "Codex", line: `codex mcp add semper --url ${url}` },
  ];
}

/** Where a platform with a form takes the connector, and what it asks for. */
export interface ConnectorPlace {
  /** How to get to the form. */
  where: string;
  /** What to fill in after the name and the address. */
  then: string;
  /** What a platform the person runs themselves needs. */
  self: string;
}

/**
 * Where the person adds the connector, in the words of the platform's own
 * docs: Rakazo's, https://rakazo.com/docs/integrations/, read 2026-12-27
 * (DECISIONS 336). Undefined where Semper has no such words.
 */
export function connectorPlace(provider: string): ConnectorPlace | undefined {
  if (provider !== "rakazo") return undefined;
  return {
    where: "In Rakazo, choose Connect apps at the bottom of the sidebar. In Integrations, choose the +, then MCP server.",
    then: "Pick OAuth, and which spaces and bots can use it. Then choose Save and sign in: there is no key to paste.",
    self: "If you run Rakazo yourself, it needs no setting for this: Semper's address is a public https one. Open Rakazo at the address its WEB_ORIGIN names, or the sign-in cannot come back to it.",
  };
}

/**
 * What the person sends one agent so their words start it (DECISIONS 337):
 * a Rakazo bot can watch an MCP server's event, and Rakazo asks Semper at
 * that interval whether something waits. Undefined for a platform that
 * cannot watch.
 */
export function watchMessage(provider: string): string | undefined {
  if (provider !== "rakazo") return undefined;
  return (
    "Make a routine that watches Semper for the answers_waiting event. Give it the short name you check in to Semper with as agent, and check every 5 minutes. " +
    "When it fires, call semper_answers with that name. If Semper says something waits in another chat, call it again with that chat's id. " +
    "Act on what you get, then call semper_report."
  );
}

/** What to allow in the platform before an agent's first call goes through, or undefined (DECISIONS 303, 331, 336). */
export function runNote(provider: string): string | undefined {
  // Seen live on 2026-12-27: Claude asked before each tool, and the run waited in Duet until it was allowed.
  if (provider === "claude-duet") return "Claude asks before Duet uses each Semper tool. Allow it there, or the run waits.";
  if (provider === "rakazo") return "Rakazo may ask before a bot uses each Semper tool. Allow it there, or the run waits.";
  if (provider === "meta-muse") return "Muse may ask before it uses Semper. Allow it there, or the run waits.";
  return undefined;
}

/** How to stop a platform asking before each tool, under a quiet disclosure, or undefined. */
export function askingNote(provider: string): { title: string; text: string } | undefined {
  if (provider === "claude-duet") {
    return {
      title: "Stop Claude asking each time",
      text: "Open Semper in Claude's connectors, then Permissions, and pick Always allow. On a team, an owner may also have to turn on Allow \"Always allow\" for connector tools in Claude's organization settings: that covers every connector, for the whole team.",
    };
  }
  if (provider === "rakazo") {
    return {
      title: "Stop Rakazo asking each time",
      text: "Open Your apps, then Manage MCP servers, then Semper's Tool permissions, and set Semper's tools to Allow. Until then, a run that starts by itself waits for you, and Rakazo drops the request after 30 minutes unless you changed that.",
    };
  }
  return undefined;
}

/** Where to look when nothing has asked to connect a minute after the step opened. */
export function nothingAsked(provider: string): string {
  switch (provider) {
    case "claude-duet":
      return "Look in Claude's connectors. If Semper is there, click Connect beside it. If Claude shows an error, remove Semper there and add it again.";
    case "openai-dots":
      return "Look in your plugins in ChatGPT. If Semper is there, open it and sign in. If ChatGPT shows an error, remove it and add it again.";
    case "meta-muse":
      return "Ask Muse for the sign-in link, and open it in this browser.";
    case "rakazo":
      return "Look in the chat for a connection card and choose Connect. If there is none, add Semper in Rakazo's own form.";
  }
  return "Start the sign-in for Semper in your agent. In Claude Code: claude mcp login semper. In Codex: codex mcp login semper.";
}

/** How long a step stays open with nothing new before the sheet says where to look. */
export const STUCK_MS = 60_000;

/** What Semper's tunnel lets Cloudflare see, in one line, under the address (DECISIONS 282). */
export const TUNNEL_LINE = "Cloudflare carries this address and can read what passes through it.";

/** The quiet disclosure that holds the other doors while the tunnel is the door. */
export const OTHER_WAYS = "Other ways in";

/** The disclosure, under the relay's address, that offers Semper's tunnel once the relay is live. */
export const USE_TUNNEL = "Use a Cloudflare tunnel instead";

/** The tunnel's words while cloudflared runs with no connection to Cloudflare (DECISIONS 285). */
export const TUNNEL_RECONNECTING = "The tunnel lost its connection. Semper waits for it to come back.";

/**
 * The tunnel's light and words (DESIGN 8.2): working while cloudflared
 * downloads, starts or waits for Cloudflare, ready, needs you when the
 * address changed or cloudflared is missing, failed while it has lost its
 * connection (the address kept, DECISIONS 285), or why not. Cloudflare's wait is
 * counted from retryAt to now, so the minutes go down between reads; with no
 * now, the daemon's own words say it.
 */
export function tunnelLight(tunnel: Pick<ConnectorTunnel, "state" | "words" | "retryAt"> | undefined, name: string, now?: Date): { light: LightState; words: string } {
  switch (tunnel?.state) {
    case "ready":
      return { light: "ran", words: "Your address is ready." };
    case "starting":
      return { light: "working", words: tunnel.words || "Getting your address..." };
    case "downloading":
      return { light: "working", words: tunnel.words || "Getting cloudflared from GitHub..." };
    case "busy": {
      const at = toDate(tunnel.retryAt);
      if (!at || !now) return { light: "working", words: tunnel.words || "Cloudflare is busy. Semper tries again soon." };
      const min = Math.max(1, Math.ceil((at.getTime() - now.getTime()) / 60_000));
      return { light: "working", words: `Cloudflare is busy. Semper tries again in ${min} min.` };
    }
    case "changed":
      return { light: "needs", words: tunnel.words || `${name}'s address changed. Give it the new one.` };
    case "missing":
      return { light: "needs", words: tunnel.words || "Semper needs cloudflared, Cloudflare's free tunnel program, to open your address." };
    case "reconnecting":
      return { light: "failed", words: tunnel.words || TUNNEL_RECONNECTING };
    case "degraded":
      return { light: "failed", words: tunnel.words || "Semper's tunnel has no address. Semper keeps trying." };
  }
  return { light: "quiet", words: `Off. Turn on ${name} and Semper opens your address.` };
}

/** What the relay does and does not do, in one line, under the address. */
export const RELAY_LINE = "The Semper relay passes the encrypted bytes on and does not read them. Nothing works while this computer sleeps.";

/** The disclosure that holds the person's own Funnel. */
export const OWN_FUNNEL = "Use your own Tailscale Funnel instead (no Semper relay in the path)";

/** The disclosure that holds the person's own address (DECISIONS 281). */
export const OWN_ADDRESS = "Use another address (for testing)";

/** Beside each door the person runs themselves, which Semper cannot turn off (DECISIONS 374). */
export const SHARED_LINE =
  "If other people use this computer, turn it off before you quit Semper. While Semper is closed, another user could take its port and receive what your agents send.";

/** What a tunnel the person runs can do, in one line, beside its command. */
export const ADDRESS_LINE = "Whatever runs the tunnel can read what passes through it. Semper runs nothing for you.";

/**
 * The example command for the person's own address: a Cloudflare quick
 * tunnel to the door's own port (the daemon's official.AddressCommand). It
 * needs no account. Semper never runs it.
 */
export function addressCommand(port: number): string {
  return `cloudflared tunnel --url http://127.0.0.1:${port}`;
}

/** The address's light and words (DESIGN 8.2): ready, getting it, or why not. */
export function relayLight(relay: Pick<ConnectorRelay, "state" | "words"> | undefined, name: string): { light: LightState; words: string } {
  switch (relay?.state) {
    case "ready":
      return { light: "ran", words: "Your address is ready." };
    case "connecting":
      return { light: "working", words: "Getting your address..." };
    case "degraded":
      return { light: "failed", words: relay.words || "The Semper relay does not answer. Semper keeps trying." };
  }
  return { light: "quiet", words: `Off. Turn on ${name} and Semper opens your address.` };
}

/**
 * The Semper relay's row on Usage (DECISIONS 245): the relay's own state, in
 * the words its connector rows use. With no domain the relay is not live
 * (DECISIONS 233): its failed light, and words that say so.
 */
export function relayUsage(relay: Pick<ConnectorRelay, "state" | "domain">): { light: LightState; state: string } {
  switch (relay.state) {
    case "ready":
      return { light: "ran", state: "On" };
    case "connecting":
      return { light: "working", state: "Getting its address" };
    case "degraded":
      return { light: "failed", state: relay.domain ? "No address" : "Not live yet" };
  }
  return { light: "quiet", state: "Off" };
}

/** How words reach the platform's agents, in one line. */
export function wayBackLine(setup: Pick<ConnectorSetup, "wayBack" | "name">): string {
  if (setup.wayBack === "events") return "Your words wait in Semper, and one signed event wakes the dot to pick them up. The event carries no words.";
  return "Your words wait in Semper until the agent next checks in, or until you tell it to check Semper.";
}

/** The code's remaining minutes, for "Type it within 9 minutes". */
export function minutesLeft(until: Date | undefined, now: Date): number {
  if (!until) return 0;
  return Math.max(0, Math.ceil((until.getTime() - now.getTime()) / 60_000));
}

/**
 * A connector platform's row (DESIGN 7.5): off until the person turns it on,
 * then how many agents report and how many connections are approved. The
 * action opens the setup sheet.
 */
export function connectorConnection(setup: ConnectorSetup | undefined, status: ProviderStatus | undefined, agents: number, reach?: ReachView): ConnectionView {
  const guide = { kind: "guide", label: "Set up", disabled: false } as const;
  if (status?.health === ProviderHealth.STOPPED && status.reason === "remote") {
    const why = (status.stops.find((s) => s.scope === "all")?.message ?? "").trim().replace(/[.\s]+$/, "");
    const name = setup?.name ?? CONNECTOR_PLATFORMS[status.provider]?.name ?? status.provider;
    return {
      light: "failed",
      state: "Switched off",
      line: `The Semper team switched ${name} off for every Semper${why ? `: ${why}` : ""}. It comes back when a newer release says so.`,
      action: { ...guide, label: "Open the setup" },
    };
  }
  if (!setup) return { light: "quiet", state: "Not checked yet", line: "Reading the connector.", action: { ...guide, disabled: true } };
  if (!setup.available) return { light: "quiet", state: "Not here", line: setup.whyNot, action: { kind: "none", label: "", disabled: true } };
  if (!setup.on) {
    return { light: "quiet", state: "Off", line: "Its agents report to Semper through the Semper connector, once you set it up.", action: guide };
  }
  if (setup.listenError) return { light: "failed", state: "Door closed", line: setup.listenError, action: { ...guide, label: "Open the setup" } };
  if (connectorDoor(setup) === "relay" && setup.relay?.state === "degraded") {
    return { light: "failed", state: "No address", line: relayLight(setup.relay, setup.name).words, action: { ...guide, label: "Open the setup" } };
  }
  if (connectorDoor(setup) === "relay" && setup.relay?.state === "connecting") {
    return { light: "working", state: "Getting its address", line: "Semper is getting this computer's address on the Semper relay.", action: { ...guide, label: "Open the setup" } };
  }
  if (connectorDoor(setup) === "tunnel" && setup.tunnel) {
    const open = { ...guide, label: "Open the setup" };
    const words = tunnelLight(setup.tunnel, setup.name).words;
    switch (setup.tunnel.state) {
      case "changed":
        return { light: "needs", state: "Address changed", line: words, action: open };
      case "missing":
        return { light: "needs", state: "Needs cloudflared", line: words, action: open };
      case "degraded":
        return { light: "failed", state: "No address", line: words, action: open };
      case "reconnecting":
        return { light: "failed", state: "Reconnecting", line: words, action: open };
      case "starting":
      case "downloading":
      case "busy":
        return { light: "working", state: "Getting its address", line: "Semper is getting this computer's address from Cloudflare.", action: open };
    }
  }
  if (setup.connections.length === 0) {
    return { light: "needs", state: "Waiting for you", line: "Add the connector, then allow its request in Semper.", action: { ...guide, label: "Open the setup" } };
  }
  const line =
    agents === 0
      ? "Connected. No agent has reported yet."
      : agents === 1
        ? "1 agent reports to Semper."
        : `${agents} agents report to Semper.`;
  // "On" says only that Semper's side is ready. Whether the platform still
  // comes is what it last did (DECISIONS 301, 324): said here too, and the
  // light is bright only for one that came lately.
  return {
    light: !reach || reach.lately ? "ran" : reach.light,
    state: "On",
    line: reach ? `${line} ${reach.text}` : line,
    action: { ...guide, label: "Open the setup" },
  };
}
