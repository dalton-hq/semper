import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { platformFor } from "../lib/connections";
import { bot } from "../test/build";
import { AgentMark } from "./AgentMark";

const muninn = bot("muninn");
const of = (name: string, provider: string) => bot(name, undefined, { provider, botKey: `${provider}:${name}` });

/** What each logo in a mark is: the platform it belongs to. */
function logos(container: Element): (string | null)[] {
  return [...container.querySelectorAll(".agent-mark .logo")].map((l) => l.getAttribute("data-platform"));
}

describe("AgentMark", () => {
  it("shows the maker's logo, hidden from screen readers: the name is next to it", () => {
    const { container } = render(<AgentMark bot={muninn} />);
    const mark = container.querySelector(".agent-mark")!;
    expect(mark.getAttribute("aria-hidden")).toBe("true");
    expect(logos(container)).toEqual(["hermesagent"]);
    expect(mark.textContent).toBe("");
  });

  it.each([
    ["grokbot", "Grok_Logomark"],
    ["grokbot-official", "Grok_Logomark"],
    ["hermes", "icon-master"],
    ["claude", "claude-icon"],
    ["claude-routines", "claude-icon"],
    ["claude-desktop", "claude-icon"],
    ["claude-duet", "claude-icon"],
    ["openai-dots", "openai-"],
    ["semper", "semper-bot"],
  ])("shows %s's own file", (provider, file) => {
    const { container } = render(<AgentMark bot={of("x", provider)} />);
    expect(container.querySelector(".logo")?.getAttribute("data-mark")).toBe("logo");
    expect(container.querySelector("img")?.getAttribute("src")).toContain(file);
    expect(container.querySelector(".logo-monogram")).toBeNull();
  });

  it("shows a small terminal for a script of your own, and a letter where Semper has no logo it may show", () => {
    const own = render(<AgentMark bot={of("backup", "local")} />).container;
    expect(own.querySelector(".logo")?.getAttribute("data-mark")).toBe("glyph");
    expect(own.querySelector(".logo svg")).toBeTruthy();
    for (const [provider, letter] of [["meta-muse", "M"], ["rakazo", "R"], ["someday", "S"]] as const) {
      const { container } = render(<AgentMark bot={of("x", provider)} />);
      expect(container.querySelector(".logo-monogram")?.getAttribute("data-letters"), provider).toBe(letter);
    }
  });

  it("gives every maker the same box, wherever it shows", () => {
    const tag = (provider: string) => {
      const mark = render(<AgentMark bot={of("x", provider)} />).container.querySelector(".agent-mark")!;
      return [mark.className, mark.querySelector(".logo")?.getAttribute("data-variant"), mark.childElementCount];
    };
    for (const p of ["hermes", "claude-duet", "openai-dots", "meta-muse", "rakazo", "local", "semper"]) expect(tag(p), p).toEqual(tag("grokbot"));
  });

  it("shows a group as the logos of the makers in it, each once, in the members' order", () => {
    const team = bot("team", undefined, { isGroup: true });
    const { container } = render(<AgentMark bot={team} members={[of("a", "claude-duet"), of("b", "hermes"), of("c", "claude-duet"), of("d", "semper")]} />);
    const mark = container.querySelector(".agent-mark")!;
    expect(mark.getAttribute("data-group")).toBe("true");
    expect(mark.getAttribute("data-count")).toBe("3");
    expect(logos(container)).toEqual(["duet", "hermesagent", "semper"]);
  });

  it("counts a maker once even when its bots come from two of its platforms", () => {
    const team = bot("team", undefined, { isGroup: true });
    const { container } = render(<AgentMark bot={team} members={[of("a", "claude-duet"), of("b", "claude"), of("c", "claude-desktop")]} />);
    expect(logos(container)).toEqual(["duet"]);
    expect(platformFor("claude")?.logo?.src).toBe(platformFor("claude-duet")?.logo?.src);
  });

  it("shows four at most", () => {
    const team = bot("team", undefined, { isGroup: true });
    const members = ["claude-duet", "hermes", "openai-dots", "semper", "grokbot"].map((p) => of("x", p));
    const { container } = render(<AgentMark bot={team} members={members} />);
    expect(logos(container)).toEqual(["duet", "hermesagent", "dots", "semper"]);
  });

  it("shows a group chat's own app when Semper knows none of its members, and nothing for a group with neither", () => {
    expect(logos(render(<AgentMark bot={bot("team", undefined, { isGroup: true })} />).container)).toEqual(["hermesagent"]);
    expect(render(<AgentMark bot={bot("team", undefined, { isGroup: true, provider: "" })} />).container.innerHTML).toBe("");
  });
});
