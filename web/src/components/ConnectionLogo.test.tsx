import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { render } from "@testing-library/react";
import { ConnectorReachSchema, ProviderStopSchema } from "../gen/semper/v1/semper_pb";
import { GROK_BASIS, PLATFORMS, kitLogo, platformFor } from "../lib/connections";
import { ConnectionLogo, ProviderMark } from "./ConnectionLogo";
import { OpenInApp } from "./OpenInApp";
import { providerLine, providerState } from "./Sidebar";
import { ProviderHealth, provider, today, yesterday } from "../test/build";

describe("ProviderMark", () => {
  it("puts Hermes Agent's own icon next to a Hermes agent, the file from its repository, hidden from screen readers (DECISIONS 185)", () => {
    const { container } = render(<ProviderMark provider="hermes" />);
    const mark = container.querySelector(".logo")!;
    expect(mark.getAttribute("data-platform")).toBe("hermesagent");
    expect(mark.getAttribute("data-mark")).toBe("logo");
    expect(mark.getAttribute("aria-hidden")).toBe("true");
    const img = mark.querySelector("img")!;
    expect(img.getAttribute("src")).toContain("icon-master");
    expect(img.getAttribute("alt")).toBe("");
    // The file as it is: no mask, no recolor.
    expect(container.innerHTML).not.toMatch(/mask|filter/i);
    expect(mark.textContent).toBe("");
  });

  it("puts the Claude logo next to a Claude agent, hidden from screen readers", () => {
    const { container } = render(<ProviderMark provider="claude" />);
    const mark = container.querySelector(".logo")!;
    expect(mark.getAttribute("aria-hidden")).toBe("true");
    expect(mark.querySelector("img")?.src).toContain("claude-icon.svg");
    expect(mark.textContent).toBe("");
  });

  it("puts SpaceXSI's Grok logomark next to a Grok Bot agent that reports to Semper: no provider is the unmarked default (DECISIONS 175, 188)", () => {
    const { container } = render(<ProviderMark provider="grokbot-official" />);
    const mark = container.querySelector(".logo");
    expect(mark?.getAttribute("data-platform")).toBe("grokbot");
    expect(mark?.getAttribute("data-mark")).toBe("logo");
    expect(mark?.querySelector(".logo-monogram")).toBeNull();
    const imgs = [...container.querySelectorAll("img")];
    expect(imgs.map((i) => [i.getAttribute("src")?.includes("Grok_Logomark"), i.className])).toEqual([
      [true, "logo-mark on-light"],
      [true, "logo-mark on-dark"],
    ]);
  });

  it("puts Semper's own mark next to a bot made in Semper (DECISIONS 404)", () => {
    const { container } = render(<ProviderMark provider="semper" />);
    expect(container.querySelector(".logo")?.getAttribute("data-mark")).toBe("logo");
    expect(container.querySelector("img")?.getAttribute("src")).toContain("assets/brand/semper-bot.svg");
  });

  it("leaves an unknown provider without a mark", () => {
    expect(render(<ProviderMark provider="someday" />).container.innerHTML).toBe("");
  });

  it("draws every provider in the same place and size: logos and fallback tiles (DECISIONS 401)", () => {
    for (const p of PLATFORMS) {
      for (const variant of ["tile", "inline"] as const) {
        const { container, unmount } = render(<ConnectionLogo platform={p} variant={variant} />);
        const logo = container.querySelector(".logo")!;
        expect(logo.getAttribute("data-variant"), p.id).toBe(variant);
        expect(container.innerHTML).not.toMatch(/mask|url\(/i);
        if (["hermesagent", "duet", "claude", "claudecode", "claudedesktop", "cowork", "chat", "chrome"].includes(p.id)) {
          expect(logo.getAttribute("data-mark")).toBe("logo");
          expect(container.querySelectorAll("img").length).toBe(1);
        } else if (p.id === "grokbot" || p.id === "dots") {
          expect(logo.getAttribute("data-mark")).toBe("logo");
          expect(container.querySelectorAll("img").length).toBe(2);
        } else if (p.id === "own") {
          // No maker, so no logo and no letter: Semper's drawing of a terminal (DECISIONS 404).
          expect(logo.getAttribute("data-mark")).toBe("glyph");
          expect(container.querySelectorAll("svg").length).toBe(1);
        } else {
          expect(container.querySelector("img"), p.id).toBeNull();
          expect(logo.getAttribute("data-mark"), p.id).toBe("monogram");
          expect(container.querySelector(".logo-monogram")?.getAttribute("data-letters")).toBe(p.monogram);
        }
        unmount();
      }
    }
  });

  it("marks a two-letter tile so CSS can fit both letters", () => {
    const openclaw = PLATFORMS.find((p) => p.id === "openclaw")!;
    const one = render(<ConnectionLogo platform={openclaw} />).container.querySelector(".logo-monogram");
    const two = render(<ConnectionLogo platform={{ ...openclaw, monogram: "OC" }} />).container.querySelector(".logo-monogram");
    expect(one?.getAttribute("data-letters")).toBe("O");
    expect(one?.hasAttribute("data-two")).toBe(false);
    expect(two?.getAttribute("data-two")).toBe("true");
  });

  it("would show a vendor's logo only with its basis on record", () => {
    const grok = platformFor("grokbot")!;
    const src = "data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg'/%3E";
    const without = render(<ConnectionLogo platform={{ ...grok, logo: { src, tone: "color", basis: "" } }} />).container;
    expect(without.querySelector("img")).toBeNull();
    const withIt = render(<ConnectionLogo platform={{ ...grok, logo: { src, tone: "color", basis: "Written permission, DECISIONS 200" } }} />).container;
    expect(withIt.querySelector("img")?.getAttribute("src")).toBe(src);
    expect(withIt.querySelector(".logo")?.getAttribute("data-mark")).toBe("logo");
  });
});

describe("ConnectionLogo with an owner's pair of files", () => {
  it("shows the file for a light surface and the one for a dark one, as they are; the theme picks (DECISIONS 188)", () => {
    const grok = platformFor("grokbot")!;
    for (const variant of ["tile", "inline"] as const) {
      const { container, unmount } = render(
        <ConnectionLogo platform={{ ...grok, logo: { src: "/on-light.svg", srcDark: "/on-dark.svg", tone: "color", basis: "owner's guideline https://example.com/brand (DECISIONS 200)" } }} variant={variant} />,
      );
      const logo = container.querySelector(".logo")!;
      expect(logo.getAttribute("data-mark")).toBe("logo");
      const imgs = [...logo.querySelectorAll("img")];
      expect(imgs.map((i) => [i.getAttribute("src"), i.className])).toEqual([
        ["/on-light.svg", "logo-mark on-light"],
        ["/on-dark.svg", "logo-mark on-dark"],
      ]);
      expect(container.innerHTML).not.toMatch(/mask|filter|url\(/i);
      unmount();
    }
  });
});

describe("Grok Bot's mark, once SpaceXSI's kit file is in (DECISIONS 188)", () => {
  it("replaces the G tile everywhere Grok Bot's tile is drawn: next to its agents, in Settings and on Open in Grok Bot", () => {
    const grok = platformFor("grokbot")!;
    const before = grok.logo;
    try {
      // What assets/marks/grok/on-light and on-dark would give, read the same way as the real folder.
      (grok as { logo?: typeof before }).logo = kitLogo(
        { "../assets/marks/grok/on-light/Grok_Logomark_Black.svg": "/Grok_Logomark_Black.svg", "../assets/marks/grok/on-dark/Grok_Logomark_White.svg": "/Grok_Logomark_White.svg" },
        GROK_BASIS,
      );
      const pair = (root: Element) => [...root.querySelectorAll(".logo[data-platform='grokbot'][data-mark='logo'] img")].map((i) => [i.getAttribute("src"), i.className]);
      const want = [
        ["/Grok_Logomark_Black.svg", "logo-mark on-light"],
        ["/Grok_Logomark_White.svg", "logo-mark on-dark"],
      ];
      for (const provider of ["grokbot-official"]) {
        const { container, unmount } = render(<ProviderMark provider={provider} />);
        expect(pair(container), provider).toEqual(want);
        expect(container.querySelector(".logo-monogram"), provider).toBeNull();
        unmount();
      }
      const tile = render(<ConnectionLogo platform={platformFor("grokbot")!} />);
      expect(pair(tile.container)).toEqual(want);
      expect(tile.container.querySelector(".logo")?.getAttribute("data-variant")).toBe("tile");
      tile.unmount();
      const open = render(<OpenInApp botKey="grokbot-official:scout" botName="scout" />);
      expect(open.container.textContent).toContain("Open in Grok Bot");
      expect(pair(open.container)).toEqual(want);
      open.unmount();
    } finally {
      (grok as { logo?: typeof before }).logo = before;
    }
  });
});

describe("ProviderMark for Claude", () => {
  it.each(["claude", "claude-routines", "claude-desktop", "claude-duet"])("uses Claude's mark for %s", (provider) => {
    const { container } = render(<ProviderMark provider={provider} />);
    expect(container.querySelector("img")?.src).toContain("claude-icon.svg");
  });
});

describe("OpenInApp", () => {
  it("is not offered for an agent from a provider without an app", () => {
    expect(render(<OpenInApp botKey="hermes:hermes-agent" botName="Hermes" />).container.innerHTML).toBe("");
    expect(render(<OpenInApp botKey="claude:agent_01a" botName="Builder" />).container.innerHTML).toBe("");
  });

  it("opens a routine on claude.ai, outside Semper, with its tile beside the words", () => {
    const { container } = render(<OpenInApp botKey="claude-routines:trig_01a" botName="Nightly review" />);
    const link = container.querySelector("a");
    expect(link?.textContent).toBe("Open in Claude");
    expect(link?.getAttribute("href")).toBe("https://claude.ai/code/routines");
    expect(link?.getAttribute("target")).toBe("_blank");
    expect(link?.getAttribute("rel")).toBe("noopener noreferrer");
    expect(link?.querySelector(".logo")?.getAttribute("data-platform")).toBe("claudecode");
    expect(link?.querySelector("img")?.src).toContain("claude-icon.svg");
  });

  it("opens a Claude ask at its session in the Console", () => {
    const { container } = render(<OpenInApp botKey="claude:agent_01a" botName="Builder" entryId="sesn_01a:sevt_02" />);
    expect(container.querySelector("a")?.getAttribute("href")).toBe("https://platform.claude.com/workspaces/default/sessions/sesn_01a?event=sevt_02");
  });

  it("opens a Claude ask in the key's workspace when Semper knows it", () => {
    const { container } = render(<OpenInApp botKey="claude:agent_01a" botName="Builder" entryId="sesn_01a:sevt_02" workspace="wrkspc_01team" />);
    expect(container.querySelector("a")?.getAttribute("href")).toBe("https://platform.claude.com/workspaces/wrkspc_01team/sessions/sesn_01a?event=sevt_02");
  });
});

describe("providerLine while a provider's agents sleep", () => {
  it("says so in one quiet line, not a problem", () => {
    const now = today(9, 4);
    const p = provider(ProviderHealth.ASLEEP, now, { reason: "asleep" });
    expect(providerLine(p, now)).toEqual({
      text: "Hermes's agents are asleep. They wake when one runs or when you open one.",
      ok: true,
      quiet: true,
    });
    expect(providerState(p, now)).toBe("asleep");
  });
});

describe("providerLine for Claude", () => {
  it("says the key was refused and where to fix it", () => {
    const now = today(9, 4);
    const line = providerLine(provider(ProviderHealth.AUTH_EXPIRED, now, { provider: "claude", credentialSource: "keychain" }), now);
    expect(line).toEqual({ text: "Claude refused Semper's key. Connect it again in Settings.", ok: false });
  });
});

describe("providerLine for Hermes", () => {
  it("says the key was refused and where to fix it, not an app to open", () => {
    const now = today(9, 4);
    const line = providerLine(provider(ProviderHealth.AUTH_EXPIRED, now, { provider: "hermes", credentialSource: "keychain" }), now);
    expect(line).toEqual({ text: "Hermes refused Semper's key. Connect it again in Settings.", ok: false });
  });
});

describe("providerLine while Semper stopped calling a provider (DECISIONS 180, 181)", () => {
  const now = today(9, 4);
  it("says it was refused, in the failed light", () => {
    const refused = provider(ProviderHealth.STOPPED, now, { reason: "refused", stops: [create(ProviderStopSchema, { cause: "refused", scope: "all", what: "reads" })] });
    expect(providerLine(refused, now)).toEqual({ text: "Hermes refused Semper's reads. Semper will not try another way.", ok: false, light: "failed" });
    expect(providerState(refused, now)).toBe("stopped");
  });
});

// DECISIONS 301: Semper's own read of the connector's adapter says nothing
// of the platform. The live app said Claude Duet was "connected, checked 4 s
// ago" while Claude still called the old address; now its words come only
// from what reached Semper, and a past call is a past call.
describe("providerLine for a platform that reports to Semper", () => {
  const now = today(9, 4);
  const duet = provider(ProviderHealth.OK, now, { provider: "claude-duet", lastPollAt: timestampFromDate(new Date(now.getTime() - 4_000)) });
  const reach = (o: { blocked?: string; last?: Date; changed?: Date }) =>
    create(ConnectorReachSchema, {
      provider: "claude-duet",
      name: "Claude Duet",
      blocked: o.blocked ?? "",
      lastReachedAt: o.last ? timestampFromDate(o.last) : undefined,
      addressChangedAt: o.changed ? timestampFromDate(o.changed) : undefined,
    });

  it("never says connected or checked from Semper's own read", () => {
    expect(providerState(duet, now)).toBe("reports to Semper");
    expect(providerLine(duet, now)).toEqual({ text: "Claude Duet, reports to Semper", ok: true });
    for (const r of [reach({}), reach({ last: new Date(now.getTime() - 50_000) }), reach({ blocked: "address_changed", last: yesterday(19, 45), changed: today(8, 31) })]) {
      expect(providerState(duet, now, r)).not.toMatch(/connected|checked/);
      expect(providerLine(duet, now, r).text).not.toMatch(/connected|checked/);
    }
  });

  it("says when Claude last reached Semper, and that it has not since the address changed", () => {
    expect(providerState(duet, now, reach({ last: new Date(now.getTime() - 50_000) }))).toBe("last reached Semper 50 s ago");
    const stale = reach({ blocked: "address_changed", last: yesterday(19, 45), changed: today(8, 31) });
    expect(providerState(duet, now, stale)).toBe("not reached Semper since 19:45 yesterday");
    expect(providerLine(duet, now, stale)).toEqual({
      text: "Claude has not reached Semper since 19:45 yesterday. Your messages wait until it does. Give Claude Semper's new address.",
      ok: true,
      quiet: true,
      light: "needs",
    });
    expect(providerLine(duet, now, reach({ blocked: "door_closed" }))).toEqual({
      text: "Semper's address does not answer now, so Claude cannot reach it. Your messages wait until it does.",
      ok: false,
      light: "failed",
    });
  });

  it("keeps Grok Bot's words as they were", () => {
    const grok = provider(ProviderHealth.OK, now, { lastPollAt: timestampFromDate(new Date(now.getTime() - 4_000)) });
    expect(providerState(grok, now)).toBe("connected, checked 4 s ago");
  });
});
