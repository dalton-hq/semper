import { describe, expect, it } from "vitest";
import { handoffFor, workspaceOf } from "./handoff";

describe("handoffFor", () => {
  it("opens a Claude Code routine's page on claude.ai", () => {
    expect(handoffFor("claude-routines:trig_01nightly", "Nightly review")).toEqual({
      provider: "claude-routines",
      label: "Open in Claude",
      href: "https://claude.ai/code/routines",
    });
  });

  it("opens a Claude Managed Agents ask in the Console's session viewer, at its event", () => {
    expect(handoffFor("claude:agent_01a", "Builder", "sesn_01semper:sevt_121")).toEqual({
      provider: "claude",
      label: "Open in Claude",
      href: "https://platform.claude.com/workspaces/default/sessions/sesn_01semper?event=sevt_121",
    });
  });

  it("opens a Claude ask in the workspace the key belongs to, when Semper knows it (DECISIONS 103)", () => {
    expect(handoffFor("claude:agent_01a", "Builder", "sesn_01semper:sevt_121", "wrkspc_01team")?.href).toBe(
      "https://platform.claude.com/workspaces/wrkspc_01team/sessions/sesn_01semper?event=sevt_121",
    );
    // Anything that is not a workspace id stays out of the path: the Default workspace.
    for (const bad of ["../settings", "wrkspc_01/x", "javascript:alert(1)", "wrkspc_"]) {
      expect(handoffFor("claude:agent_01a", "Builder", "sesn_01semper:sevt_121", bad)?.href).toBe(
        "https://platform.claude.com/workspaces/default/sessions/sesn_01semper?event=sevt_121",
      );
    }
  });

  it("reads Claude's workspace from the provider statuses", () => {
    const providers = [
      { provider: "hermes", workspaceId: "" },
      { provider: "claude", workspaceId: "wrkspc_01team" },
    ];
    expect(workspaceOf(providers, "claude")).toBe("wrkspc_01team");
    expect(workspaceOf(providers, "hermes")).toBe("");
    expect(workspaceOf(undefined, "claude")).toBe("");
  });

  it("has no hand-off for a Claude agent without a session, a malformed entry, or a provider without an app", () => {
    expect(handoffFor("claude:agent_01a", "Builder")).toBeUndefined();
    expect(handoffFor("claude:agent_01a", "Builder", "sesn_01/../x:sevt_1")).toBeUndefined();
    expect(handoffFor("claude:agent_01a", "Builder", "javascript:alert(1)")).toBeUndefined();
    expect(handoffFor("hermes:hermes-agent", "Hermes")).toBeUndefined();
    // A provider Semper no longer has: its history stays, with nothing to open.
    expect(handoffFor("grokbot:a1", "standup")).toBeUndefined();
  });

  it("opens an agent that reports to Semper with Grok Bot's prompt link, by its share link's id, else says where (DECISIONS 175)", () => {
    const h = handoffFor("grokbot-official:scout", "scout", undefined, undefined, "bot_scout1");
    expect(h).toEqual(expect.objectContaining({ provider: "grokbot-official", label: "Open in Grok Bot", href: "grokbot://app/v1/prompt?id=bot_scout1" }));
    const none = handoffFor("grokbot-official:scout", "scout");
    expect(none?.href).toBeUndefined();
    expect(none?.hint).toMatch(/go to scout's chat/);
  });
});
