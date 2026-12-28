import { describe, expect, it } from "vitest";
import {
  PLATFORMS,
  claudeConnection,
  claudeMeta,
  connectedOnly,
  desktopConnection,
  desktopMeta,
  hermesConnection,
  hermesMeta,
  GROK_KIT,
  GROK_BASIS,
  kitLogo,
  permittedLogo,
  platformFor,
  plannedConnection,
  providerProblem,
  routinesConnection,
  routinesMeta,
  sendStopped,
  stopLines,
  officialConnection,
  FIRST_PLATFORMS,
  comesFirst,
  foldPlatforms,
  moreLabel,
  platformInUse,
} from "./connections";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { ProviderStopSchema, type ProviderStop } from "../gen/semper/v1/semper_pb";
import { ProviderHealth, provider, today } from "../test/build";

const now = today(9, 4);

describe("PLATFORMS", () => {
  it("lists the ones supported now first, then the ones that come soon, then the rest in the order More platforms shows them (DECISIONS 280, 405)", () => {
    expect(PLATFORMS.map((p) => p.name)).toEqual([
      "Grok Bot",
      "Hermes Agent",
      "Your own bots",
      "Claude Duet",
      "OpenAI dots",
      "Meta Muse",
      "Rakazo",
      "Claude Managed Agents",
      "Claude Code routines",
      "Claude Desktop local tasks",
      "Claude Cowork scheduled tasks",
      "Claude chat scheduled tasks",
      "Claude in Chrome shortcuts",
      "Another MCP agent",
      "OpenClaw",
    ]);
    const by = (a: string) => PLATFORMS.filter((p) => p.availability === a).map((p) => p.id);
    expect(by("live")).toEqual(["grokbot", "hermesagent", "own", "mcpagent"]);
    expect(by("soon")).toEqual(["duet", "dots", "muse"]);
    expect(by("later")).toEqual(["rakazo", "claude", "claudecode", "claudedesktop", "openclaw"]);
    expect(by("no-api")).toEqual(["cowork", "chat", "chrome"]);
  });

  it("gives every platform a unique id and a monogram of one or two capital letters", () => {
    expect(new Set(PLATFORMS.map((p) => p.id)).size).toBe(PLATFORMS.length);
    for (const p of PLATFORMS) expect(p.monogram).toMatch(/^[A-Z]{1,2}$/);
  });

  it("gives each provider its initial, or two letters where providers share one (DECISIONS 173)", () => {
    const providers = PLATFORMS.filter((p) => p.provider);
    expect(Object.fromEntries(providers.map((p) => [p.provider, p.monogram]))).toEqual({
      "grokbot-official": "G",
      hermes: "H",
      claude: "CM",
      "claude-routines": "CC",
      "claude-desktop": "CD",
      "claude-duet": "CU",
      "openai-dots": "OD",
      "meta-muse": "M",
      rakazo: "R",
      local: "Y",
      "mcp-agent": "A",
    });
    // Tell providers apart at a glance: no two share a tile.
    expect(new Set(providers.map((p) => p.monogram)).size).toBe(providers.length);
    // Each starts with the platform's own initial.
    for (const p of PLATFORMS) expect(p.monogram.charAt(0)).toBe(p.name.charAt(0).toUpperCase());
  });

  it("enables only the listed provider marks (DECISIONS 401)", () => {
    const claude = ["duet", "claude", "claudecode", "claudedesktop", "cowork", "chat", "chrome"];
    const withLogo = new Set(["hermesagent", "grokbot", ...claude, "dots"]);
    for (const p of PLATFORMS) {
      if (withLogo.has(p.id)) continue;
      expect(p.logo, p.id).toBeUndefined();
      expect(permittedLogo(p), p.id).toBeUndefined();
    }
    const hermes = permittedLogo(PLATFORMS.find((p) => p.id === "hermesagent")!);
    expect(hermes?.src).toContain("icon-master");
    // Its own colors, as the file has them, and why it shows, with the day its rules were read.
    expect(hermes?.tone).toBe("color");
    expect(hermes?.basis).toContain("github.com/NousResearch/hermes-agent");
    expect(hermes?.basis).toMatch(/\b2026-11-17\b/);
    expect(hermes?.basis).toContain("DECISIONS 185");
    // Its basis, as in testdata/logos/permitted.json: common use, which Nous Research has not approved (DECISIONS 187).
    expect(hermes?.basis.startsWith("common use, not approved by its owner (DECISIONS 185, 187).")).toBe(true);
    const grok = permittedLogo(PLATFORMS.find((p) => p.id === "grokbot")!);
    expect(grok?.src).toMatch(/Grok_Logomark_Dark\.svg/);
    expect(grok?.srcDark).toMatch(/Grok_Logomark_Light\.svg/);
    expect(grok?.basis).toMatch(/^owner's guideline https:\/\/x\.ai\/legal\/brand-guidelines\b/);
    for (const id of [...claude, "dots"]) {
      const logo = permittedLogo(PLATFORMS.find((p) => p.id === id)!);
      expect(logo?.basis, id).toMatch(/^common use, not approved by its owner\b/);
      expect(logo?.src, id).toContain(id === "dots" ? "/svgl/openai-light.svg" : "/gilbarbara/claude-icon.svg");
      if (id === "dots") expect(logo?.srcDark).toContain("/svgl/openai-dark.svg");
      else expect(logo?.srcDark).toBeUndefined();
    }
  });

  it("turns Grok Bot's tile into SpaceXSI's mark once its kit file is in assets/marks/grok (DECISIONS 188)", () => {
    // The kit is in: black logomark on light, white on dark, unchanged from SpaceXSI's zip.
    expect(Object.keys(GROK_KIT).sort()).toEqual([
      "../assets/marks/grok/on-dark/Grok_Logomark_Light.svg",
      "../assets/marks/grok/on-light/Grok_Logomark_Dark.svg",
    ]);
    const logo = kitLogo(GROK_KIT, GROK_BASIS);
    expect(logo?.src).toMatch(/Grok_Logomark_Dark\.svg/);
    expect(logo?.srcDark).toMatch(/Grok_Logomark_Light\.svg/);
    expect(logo?.tone).toBe("color");
    expect(GROK_BASIS).toMatch(/^owner's guideline https:\/\/x\.ai\/legal\/brand-guidelines\b/);
    expect(GROK_BASIS).toContain("DECISIONS 188");
    expect(platformFor("grokbot")?.logo?.src).toMatch(/Grok_Logomark_Dark\.svg/);
  });

  it("reads a kit's files by where they sit: one file for both themes, or on-light/ and on-dark/", () => {
    const why = "owner's guideline https://example.com/brand, read 2027-01-01 (DECISIONS 200)";
    const one = { "../assets/marks/grok/Grok_Logomark.svg": "/Grok_Logomark.svg" };
    expect(kitLogo(one, why)).toEqual({ src: "/Grok_Logomark.svg", tone: "color", basis: why });
    const pair = { "../assets/marks/grok/on-light/Grok_Black.svg": "/Grok_Black.svg", "../assets/marks/grok/on-dark/Grok_White.svg": "/Grok_White.svg" };
    expect(kitLogo(pair, why)).toEqual({ src: "/Grok_Black.svg", srcDark: "/Grok_White.svg", tone: "color", basis: why });
    // When it cannot tell which file is which, it shows none: the tile stays, honestly.
    expect(kitLogo({ "../assets/marks/grok/a.svg": "/a.svg", "../assets/marks/grok/b.svg": "/b.svg" }, why)).toBeUndefined();
    expect(kitLogo({ "../assets/marks/grok/on-light/a.svg": "/a.svg" }, why)).toBeUndefined();
    expect(kitLogo({ ...one, ...pair }, why)).toBeUndefined();
    // Without a basis on record, nothing shows.
    expect(permittedLogo({ ...platformFor("grokbot")!, logo: kitLogo(one, "") })).toBeUndefined();
  });

  it("shows a logo only with its basis on record", () => {
    const grok = platformFor("grokbot")!;
    const logo = { src: "data:image/svg+xml,<svg/>", tone: "mono" as const };
    expect(permittedLogo({ ...grok, logo: { ...logo, basis: "" } })).toBeUndefined();
    expect(permittedLogo({ ...grok, logo: { ...logo, basis: "   " } })).toBeUndefined();
    expect(permittedLogo({ ...grok, logo: { ...logo, basis: "Email from the vendor, 2027-01-05, DECISIONS 200" } })?.src).toBe(logo.src);
  });

  it("the live platforms are backed by a provider, so their agents get their tile", () => {
    expect(PLATFORMS.filter((p) => p.provider).map((p) => p.provider)).toEqual([
      "grokbot-official",
      "hermes",
      "local",
      "claude-duet",
      "openai-dots",
      "meta-muse",
      "rakazo",
      "claude",
      "claude-routines",
      "claude-desktop",
      "mcp-agent",
    ]);
    // Old history kept under "grokbot" wears Grok Bot's tile too.
    expect(platformFor("grokbot")?.name).toBe("Grok Bot");
    // Their agents report through the Semper connector (DECISIONS 198).
    expect(platformFor("claude-duet")?.name).toBe("Claude Duet");
    expect(platformFor("openai-dots")?.name).toBe("OpenAI dots");
    expect(platformFor("claude-desktop")?.name).toBe("Claude Desktop local tasks");
    expect(platformFor("hermes")?.name).toBe("Hermes Agent");
    expect(platformFor("claude")?.name).toBe("Claude Managed Agents");
    expect(platformFor("claude-routines")?.name).toBe("Claude Code routines");
  });
});

describe("More platforms (DECISIONS 280)", () => {
  const status = (over: Parameters<typeof provider>[2] = {}, health = ProviderHealth.OK) => provider(health, now, over);

  it("puts Grok Bot, Hermes Agent, Claude Duet, OpenAI dots, Meta Muse, Rakazo and the person’s own first, in that order", () => {
    expect(FIRST_PLATFORMS.map((id) => PLATFORMS.find((p) => p.id === id)?.name)).toEqual(["Grok Bot", "Hermes Agent", "Your own bots", "Claude Duet", "OpenAI dots", "Meta Muse"]);
  });

  it("knows the six by platform id or by provider", () => {
    for (const key of ["grokbot", "grokbot-official", "hermesagent", "hermes", "duet", "claude-duet", "dots", "openai-dots", "muse", "meta-muse", "own", "local"]) expect(comesFirst(key), key).toBe(true);
    for (const key of ["claude", "claude-routines", "claudecode", "claude-desktop", "rakazo", "cowork", "chat", "chrome", "mcp-agent", "mcpagent", "openclaw", "unknown"]) {
      expect(comesFirst(key), key).toBe(false);
    }
  });

  it("counts a platform as in use when it is connected or on, or when it needs you", () => {
    expect(platformInUse(undefined)).toBe(false);
    expect(platformInUse(status({ provider: "claude", credentialSource: "keychain" }))).toBe(true);
    // Connected but failing: a problem light, so it shows.
    expect(platformInUse(status({ provider: "claude", credentialSource: "keychain" }, ProviderHealth.AUTH_EXPIRED))).toBe(true);
    // Switched off by the Semper team: it says why it stopped.
    expect(platformInUse(status({ provider: "mcp-agent", credentialSource: "", reason: "remote" }, ProviderHealth.STOPPED))).toBe(true);
    // The connector is on, even before it has a sign-in: Waiting for you.
    expect(platformInUse(undefined, true)).toBe(true);
    // Disconnected, with only its history left: folded again.
    expect(platformInUse(status({ provider: "claude", credentialSource: "" }))).toBe(false);
  });

  it("shows the six first, then what is in use in its usual place, and folds the rest in order", () => {
    const keys = PLATFORMS.map((p) => p.id);
    const inUse = new Set(["mcpagent", "claudedesktop"]);
    const { shown, more } = foldPlatforms(keys, (k) => k, (k) => inUse.has(k));
    expect(shown).toEqual(["grokbot", "hermesagent", "own", "duet", "dots", "muse", "claudedesktop", "mcpagent"]);
    expect(more).toEqual(["rakazo", "claude", "claudecode", "cowork", "chat", "chrome", "openclaw"]);
  });

  it("keeps the six in their order whatever order a list comes in", () => {
    const tools = ["rakazo", "meta-muse", "claude-duet", "grokbot-official", "openai-dots", "claude", "hermes", "mcp-agent"];
    const { shown, more } = foldPlatforms(tools, (k) => k, () => false);
    expect(shown).toEqual(["grokbot-official", "hermes", "claude-duet", "openai-dots", "meta-muse"]);
    expect(more).toEqual(["rakazo", "claude", "mcp-agent"]);
  });

  it("names the fold with its count", () => {
    expect(moreLabel(8)).toBe("More platforms (8)");
    expect(moreLabel(1)).toBe("More platforms (1)");
  });
});

describe("plannedConnection", () => {
  it("says not connected, why, and keeps Connect off", () => {
    const openclaw = PLATFORMS.find((p) => p.id === "openclaw");
    expect(plannedConnection(openclaw!)).toEqual({
      light: "quiet",
      state: "Not connected",
      line: "Coming later",
      action: { kind: "connect", label: "Connect", disabled: true },
    });
  });

  it("says Soon for a platform that comes next, with nothing to click (DECISIONS 405)", () => {
    for (const id of ["duet", "dots", "muse"]) {
      expect(plannedConnection(PLATFORMS.find((p) => p.id === id)!), id).toEqual({ light: "quiet", state: "Soon", line: "", action: { kind: "none", label: "", disabled: true } });
    }
  });

  it("says plainly that Claude has no way for other apps to read its other scheduled work, and links to it", () => {
    // Claude Duet left this list: it reports through the Semper connector (DECISIONS 203, amends 088).
    for (const id of ["cowork", "chat", "chrome"]) {
      const p = PLATFORMS.find((x) => x.id === id)!;
      const v = plannedConnection(p);
      expect(v.state).toBe("Not readable");
      expect(v.line).toMatch(/^Claude has no way for other apps to read these yet\./);
      expect(p.link?.href).toMatch(/^https:\/\/(claude\.ai|support\.claude\.com)\//);
    }
    expect(plannedConnection(PLATFORMS.find((x) => x.id === "cowork")!).line).toContain("Scheduled in Claude's sidebar");
  });
});

describe("desktopConnection", () => {
  it("is off until turned on, then says what it reads and that it never writes there", () => {
    expect(desktopConnection(undefined, now)).toEqual({
      light: "quiet",
      state: "Off",
      line: "Semper can read your local scheduled tasks and the sessions their runs made, from Claude's folder on this computer. It never writes there.",
      action: { kind: "connect", label: "Turn on", disabled: false },
    });
    const on = desktopConnection(provider(ProviderHealth.OK, new Date(now.getTime() - 10_000)), now);
    expect(on.state).toBe("On");
    expect(on.action).toEqual({ kind: "disconnect", label: "Turn off", disabled: false });
    expect(desktopMeta({ ...provider(ProviderHealth.OK, now), address: "/Users/me/.claude" })).toBe(
      "Reads /Users/me/.claude. Never writes there. Which session belongs to which task is a guess, marked inferred.",
    );
  });
});

describe("providerProblem", () => {
  it("names the app to open for a provider with no words of its own, and asks for Retry", () => {
    const p = provider(ProviderHealth.AUTH_EXPIRED, now, { provider: "claude-desktop" });
    expect(providerProblem(p)).toBe("Claude Desktop sign-in expired. Open the Claude Desktop app, then click Retry.");
    expect(providerProblem(provider(ProviderHealth.DISCONNECTED, now))).toBe("Semper cannot reach Hermes. Check your connection, then click Retry.");
    expect(providerProblem(provider(ProviderHealth.DEGRADED, now, { reason: "timeouts" }))).toBe(
      "Hermes is not answering well: timeouts. What you see may be out of date.",
    );
  });

  it("is nothing while a provider's agents only sleep", () => {
    expect(providerProblem(provider(ProviderHealth.ASLEEP, now, { reason: "asleep" }))).toBeUndefined();
  });
});

describe("The lab's stand-ins", () => {
  it("say they are the lab's, on every row that is one", () => {
    const mock = (name: string) => provider(ProviderHealth.OK, today(9), { provider: name, credentialSource: "mock" });
    expect(hermesMeta(mock("hermes"), true)).toBe("Lab mode: the lab's stand-in for Hermes, with a made-up agent. Nothing reaches a real Hermes.");
    expect(claudeMeta(mock("claude"), true)).toBe("Lab mode: the lab's stand-in for Claude, with made-up agents. Nothing reaches Claude.");
    expect(routinesMeta(mock("claude-routines"), true)).toBe("Lab mode: the lab's stand-in for Claude Code, with made-up routines. Nothing reaches Claude.");
    expect(hermesMeta(provider(ProviderHealth.OK, today(9), { provider: "hermes", credentialSource: "keychain", address: "http://127.0.0.1:8642" }), true)).toBe(
      "Reads Hermes at http://127.0.0.1:8642. The key is in your keychain.",
    );
  });
});

describe("hermesConnection", () => {
  const hermes = (health: ProviderHealth, extra = {}) =>
    provider(health, new Date(now.getTime() - 5_000), { provider: "hermes", credentialSource: "keychain", address: "http://127.0.0.1:8642", ...extra });

  it("offers Connect while Hermes is not connected", () => {
    expect(hermesConnection(undefined, now)).toEqual({
      light: "quiet",
      state: "Not connected",
      line: "Connect a Hermes Agent on this computer, or on another machine over https.",
      action: { kind: "connect", label: "Connect", disabled: false },
    });
  });

  it("is connected after a good read, and says when it was checked", () => {
    const c = hermesConnection(hermes(ProviderHealth.OK), now);
    expect(c).toMatchObject({ light: "ran", state: "Connected", line: "Checked 5 s ago.", action: { kind: "check", label: "Check now" } });
  });

  it("says the key was refused and how to fix it", () => {
    const c = hermesConnection(hermes(ProviderHealth.AUTH_EXPIRED), now);
    expect(c.light).toBe("failed");
    expect(c.state).toBe("Key refused");
    expect(c.line).toBe("Hermes refused Semper's key. Connect again with API_SERVER_KEY from ~/.hermes/.env.");
    expect(c.action).toEqual({ kind: "connect", label: "Connect again", disabled: false });
  });

  it("says why it did not start, and takes a new key (DECISIONS 319)", () => {
    const why = "The key for hermes-agent is not in your keychain. Connect Hermes again.";
    const want = { light: "failed", state: "Not started", line: why };
    const p = hermes(ProviderHealth.STOPPED, { reason: why });
    expect(hermesConnection(p, now)).toEqual({ ...want, action: { kind: "connect", label: "Connect again", disabled: false } });
    expect(claudeConnection({ ...p, provider: "claude" }, now)).toMatchObject(want);
    expect(routinesConnection({ ...p, provider: "claude-routines" }, 0)).toMatchObject({ ...want, action: { label: "Add routine" } });
    expect(desktopConnection({ ...p, provider: "claude-desktop" }, now)).toMatchObject({ ...want, action: { label: "Turn off" } });
  });

  it("is degraded when Hermes does not answer, and offers Retry", () => {
    const c = hermesConnection(hermes(ProviderHealth.DEGRADED), now);
    expect(c.state).toBe("Degraded");
    expect(c.line).toBe("Hermes is not answering well. What you see may be out of date.");
    expect(c.action.kind).toBe("retry");
  });

  it("says not checked yet before the first read, and is not connected after a disconnect", () => {
    const c = hermesConnection(hermes(ProviderHealth.UNSPECIFIED, { lastPollAt: undefined, lastOkAt: undefined }), now);
    expect(c).toMatchObject({ light: "quiet", state: "Not checked yet", action: { kind: "check" } });
    expect(hermesConnection(hermes(ProviderHealth.OK, { credentialSource: "" }), now)).toMatchObject({ state: "Not connected", action: { kind: "connect" } });
  });

  it("is asleep, quietly, when its agents sleep, and offers to wake them", () => {
    expect(hermesConnection(hermes(ProviderHealth.ASLEEP, { reason: "asleep" }), now)).toEqual({
      light: "quiet",
      state: "Asleep",
      line: "Hermes's agents are asleep. They wake when one runs or when you open one.",
      action: { kind: "check", label: "Wake now", disabled: false },
    });
  });

  it("names a certificate problem plainly, in the same row with Retry (DECISIONS 109)", () => {
    const c = hermesConnection(
      hermes(ProviderHealth.DEGRADED, { address: "https://hermes.example.com", reason: "certificate: its certificate has expired or is not valid yet" }),
      now,
    );
    expect(c).toEqual({
      light: "failed",
      state: "Degraded",
      line: "Semper stopped reading Hermes: its certificate has expired or is not valid yet. The key was not sent. Fix the certificate on the server, then click Retry.",
      action: { kind: "retry", label: "Retry", disabled: false },
    });
  });

  it("names where Semper reads Hermes and where the key is, never the key", () => {
    expect(hermesMeta(hermes(ProviderHealth.OK))).toBe("Reads Hermes at http://127.0.0.1:8642. The key is in your keychain.");
    expect(hermesMeta(hermes(ProviderHealth.OK, { address: "https://vps.tail1234.ts.net" }))).toBe(
      "Reads Hermes at https://vps.tail1234.ts.net. The key is in your keychain.",
    );
    expect(hermesMeta(hermes(ProviderHealth.OK, { credentialSource: "mock", address: "" }))).toBe(
      "Demo mode: a mock Hermes with a made-up agent. Nothing reaches a real Hermes.",
    );
  });

  it("says the key problem in Hermes's words for the degraded line elsewhere", () => {
    expect(providerProblem(hermes(ProviderHealth.AUTH_EXPIRED))).toBe("Hermes refused Semper's key. Connect again with API_SERVER_KEY from ~/.hermes/.env.");
  });
});

describe("claudeConnection", () => {
  const claude = (health: ProviderHealth, extra = {}) =>
    provider(health, new Date(now.getTime() - 5_000), { provider: "claude", credentialSource: "keychain", address: "https://api.anthropic.com", ...extra });

  it("offers Connect while Claude is not connected", () => {
    expect(claudeConnection(undefined, now)).toEqual({
      light: "quiet",
      state: "Not connected",
      line: "Connect with a Claude API key. Semper reads every agent in its workspace.",
      action: { kind: "connect", label: "Connect", disabled: false },
    });
  });

  it("is connected after a good read", () => {
    expect(claudeConnection(claude(ProviderHealth.OK), now)).toMatchObject({ light: "ran", state: "Connected", line: "Checked 5 s ago." });
  });

  it("says the key was refused and how to fix it", () => {
    const c = claudeConnection(claude(ProviderHealth.AUTH_EXPIRED), now);
    expect(c).toMatchObject({ light: "failed", state: "Key refused", action: { kind: "connect", label: "Connect again" } });
    expect(c.line).toBe("Claude refused Semper's API key. Connect again with a key from the Claude Console.");
  });

  it("names where Semper reads Claude and where the key is, never the key", () => {
    expect(claudeMeta(claude(ProviderHealth.OK))).toBe("Reads Claude at https://api.anthropic.com. The key is in your keychain.");
    expect(claudeMeta(claude(ProviderHealth.OK, { workspaceId: "wrkspc_01team" }))).toBe(
      "Reads Claude at https://api.anthropic.com. The key is in your keychain. Console links open in the workspace wrkspc_01team.",
    );
    expect(claudeMeta(claude(ProviderHealth.OK, { credentialSource: "mock" }))).toBe("Demo mode: a mock Claude with made-up agents. Nothing reaches Claude.");
  });
});

describe("routinesConnection", () => {
  const routines = (health: ProviderHealth, extra = {}) =>
    provider(health, now, { provider: "claude-routines", credentialSource: "keychain", address: "https://api.anthropic.com", ...extra });

  it("offers Add routine, and says plainly what Semper can and cannot do", () => {
    expect(routinesConnection(undefined, 0)).toEqual({
      light: "quiet",
      state: "Not connected",
      line: "Add a routine by its fire URL and token. Semper can start it; it cannot read what it did.",
      action: { kind: "connect", label: "Add routine", disabled: false },
    });
  });

  it("counts the routines and is never shown as broken", () => {
    for (const health of [ProviderHealth.OK, ProviderHealth.UNSPECIFIED]) {
      const c = routinesConnection(routines(health), 2);
      expect(c).toEqual({
        light: "ran",
        state: "2 routines",
        line: "Semper starts them with what you type. Claude Code has no API to read what they did.",
        action: { kind: "connect", label: "Add routine", disabled: false },
      });
    }
    expect(routinesConnection(routines(ProviderHealth.OK), 1).state).toBe("1 routine");
  });

  it("names where the tokens are, never a token", () => {
    expect(routinesMeta(routines(ProviderHealth.OK))).toBe("Starts routines at https://api.anthropic.com. Each token is in your keychain.");
    expect(routinesMeta(routines(ProviderHealth.OK, { credentialSource: "mock" }))).toBe("Demo mode: made-up routines. Nothing reaches Claude.");
  });
});

describe("connectedOnly", () => {
  it("keeps the providers Semper runs, and leaves out one whose history is all that is left", () => {
    const running = provider(ProviderHealth.OK, now);
    const left = provider(ProviderHealth.OK, now, { provider: "hermes", credentialSource: "" });
    expect(connectedOnly([running, left])).toEqual([running]);
  });
});

// Stops (DECISIONS 180, 181): what Semper stopped calling, and why.
function stop(extra: Partial<Omit<ProviderStop, "$typeName">>): ProviderStop {
  return create(ProviderStopSchema, { cause: "refused", since: timestampFromDate(now), canAllowAgain: true, ...extra });
}
const readsRefused = stop({ scope: "all", what: "reads", method: "listAgents", status: 403, message: "Forbidden" });
const sendsRefused = stop({ scope: "sends", what: "sends", method: "POST /v1/runs", status: 403, message: "This client may not start runs" });
const remoteOff = stop({ cause: "remote", scope: "all", message: "Hermes asked us to pause.", canAllowAgain: false });

describe("a keyed row when Semper stopped calling its provider", () => {
  it("is stopped when Hermes refused Semper's reads, says it will not try another way, and offers to turn it back on", () => {
    const p = provider(ProviderHealth.STOPPED, now, { reason: "refused", stops: [readsRefused] });
    const c = hermesConnection(p, now);
    expect(c.light).toBe("failed");
    expect(c.state).toBe("Stopped");
    expect(c.line).toBe("Hermes refused Semper's reads. Semper will not try another way.");
    expect(c.detail).toBe("Hermes answered HTTP 403: Forbidden.");
    expect(c.action).toEqual({ kind: "allow", label: "Turn back on", disabled: false, scope: "all" });
  });

  it("is switched off by the Semper team's release, with its reason, and offers nothing to click", () => {
    const c = hermesConnection(provider(ProviderHealth.STOPPED, now, { reason: "remote", stops: [remoteOff] }), now);
    expect(c.light).toBe("failed");
    expect(c.state).toBe("Switched off");
    expect(c.line).toBe("The Semper team switched Hermes off for every Semper: Hermes asked us to pause. It comes back when a newer release says so.");
    expect(c.action.kind).toBe("none");
    const bare = hermesConnection(provider(ProviderHealth.STOPPED, now, { reason: "remote", stops: [stop({ cause: "remote", scope: "all", canAllowAgain: false })] }), now);
    expect(bare.line).toBe("The Semper team switched Hermes off for every Semper. It comes back when a newer release says so.");
  });

  it("says in one sentence why it did not start, and offers to connect again", () => {
    const why = "The key for hermes-agent is not in your keychain. Connect Hermes again.";
    const c = hermesConnection(provider(ProviderHealth.STOPPED, now, { reason: why }), now);
    expect(c.light).toBe("failed");
    expect(c.state).toBe("Not started");
    expect(c.line).toBe(why);
    expect(c.action).toEqual({ kind: "connect", label: "Connect again", disabled: false });
  });

  it("keeps its own light while only one kind of call is stopped, and lists that stop with its own button", () => {
    const p = provider(ProviderHealth.OK, new Date(now.getTime() - 10_000), { stops: [sendsRefused] });
    const c = hermesConnection(p, now);
    expect(c.state).toBe("Connected");
    expect(stopLines(p)).toEqual([
      {
        scope: "sends",
        text: "Hermes refused Semper's sends. Semper will not try another way.",
        detail: "Hermes answered HTTP 403: This client may not start runs.",
        canAllowAgain: true,
      },
    ]);
    // A stop that stops every call is the row itself, not a line under it.
    expect(stopLines(provider(ProviderHealth.STOPPED, now, { reason: "refused", stops: [readsRefused] }))).toEqual([]);
  });

  it("says what Hermes said when its answer was not an error", () => {
    const p = provider(ProviderHealth.OK, now, { stops: [stop({ scope: "answers", what: "answers", status: 200, message: "This client is not permitted." })] });
    expect(stopLines(p)[0]!.detail).toBe("Hermes answered: This client is not permitted.");
  });

  it("is not a problem for the Inbox's notice: the row and the sidebar say it, with what to click", () => {
    expect(providerProblem(provider(ProviderHealth.STOPPED, now, { reason: "refused", stops: [readsRefused] }))).toBeUndefined();
  });
});

describe("sendStopped", () => {
  it("says why a message cannot go when sends or every call are stopped, and nothing otherwise", () => {
    expect(sendStopped(provider(ProviderHealth.OK, now))).toBeUndefined();
    expect(sendStopped(undefined)).toBeUndefined();
    expect(sendStopped(provider(ProviderHealth.OK, now, { stops: [sendsRefused] }))).toBe("Hermes refused Semper's sends. Semper will not try another way.");
    expect(sendStopped(provider(ProviderHealth.OK, now, { stops: [stop({ scope: "answers", what: "answers" })] }))).toBeUndefined();
    expect(sendStopped(provider(ProviderHealth.STOPPED, now, { reason: "refused", stops: [readsRefused] }))).toBe(
      "Hermes refused Semper's reads. Semper will not try another way.",
    );
  });
});

describe("official mode on Grok Bot's row (DECISIONS 175)", () => {
  it("says official mode is on, how many agents report, and opens the guide", () => {
    const v = officialConnection(true, 3);
    expect(v.light).toBe("ran");
    expect(v.state).toBe("Official mode");
    expect(v.line).toBe("3 agents report to Semper.");
    expect(v.action).toEqual({ kind: "guide", label: "Open the guide", disabled: false });
  });

  // semper-provider-off: grokbot-official (DECISIONS 181): its own line, its own words.
  it("says official mode is switched off, with the release's reason, and keeps the guide", () => {
    const off = provider(ProviderHealth.STOPPED, now, {
      provider: "grokbot-official",
      reason: "remote",
      stops: [stop({ cause: "remote", scope: "all", message: "Grok Bot asked us to pause.", canAllowAgain: false })],
    });
    const v = officialConnection(true, 3, off);
    expect(v.light).toBe("failed");
    expect(v.state).toBe("Switched off");
    expect(v.line).toBe("The Semper team switched Grok Bot's official mode off for every Semper: Grok Bot asked us to pause. It comes back when a newer release says so.");
    expect(v.action).toEqual({ kind: "guide", label: "Open the guide", disabled: false });
    // A message to an agent that reports cannot go, and the box says why.
    expect(sendStopped(off)).toBe(v.line);
    // Running: as before.
    expect(officialConnection(true, 3, provider(ProviderHealth.OK, now, { provider: "grokbot-official" })).state).toBe("Official mode");
  });

  it("offers Connect, which opens the guide, until it is on", () => {
    const v = officialConnection(false, 0);
    expect(v).toMatchObject({ light: "quiet", state: "Not connected", action: { kind: "guide", label: "Connect", disabled: false } });
  });
});
