import { afterEach, describe, expect, it, vi } from "vitest";
import { createElement } from "react";
import { render } from "@testing-library/react";
import { create } from "@bufbuild/protobuf";
import { ActionState, GetRunResponseSchema, SendStatusSchema, SetViewingResponseSchema, UpdateKind, Verb, WatchEventsResponseSchema } from "../gen/semper/v1/semper_pb";
import { demoData } from "../demo/snapshot";
import { SemperProvider, type SemperData } from "./data";
import { handedRuns, staleKeys, useViewing } from "./live";
import { BotHealth, ProviderHealth, bot, provider, run, today } from "../test/build";

describe("staleKeys", () => {
  it("refreshes what a verb changed: the agent with its routines, or the agent's runs", () => {
    const action = (verb: Verb) =>
      create(WatchEventsResponseSchema, {
        seq: 9n,
        type: "action.delivered",
        entity: { case: "action", value: { verb, botKey: "hermes:triage", state: ActionState.DELIVERED } },
      });
    expect(staleKeys(action(Verb.ROUTINE))).toEqual([["snapshot"]]);
    expect(staleKeys(action(Verb.RATE))).toEqual([["runs", "hermes:triage"]]);
    expect(staleKeys(action(Verb.STOP))).toEqual([["snapshot"]]);
    expect(staleKeys(action(Verb.ANSWER))).toEqual([["snapshot"]]);
  });

  it("refreshes official mode's guide when an agent that reports to Semper checks in (DECISIONS 175)", () => {
    const ev = (p: string) => create(WatchEventsResponseSchema, { seq: 3n, type: "bot.seen", entity: { case: "bot", value: { botKey: `${p}:scout`, provider: p } } });
    expect(staleKeys(ev("grokbot-official"))).toEqual([["snapshot"], ["official"]]);
    expect(staleKeys(ev("hermes"))).toEqual([["snapshot"]]);
  });

  it("refreshes the hooks and one hook's log when a hook changes or fires (DECISIONS 218)", () => {
    const saved = create(WatchEventsResponseSchema, { seq: 4n, type: "hook.saved", entity: { case: "hook", value: { id: "hk_1", name: "Receipts" } } });
    expect(staleKeys(saved)).toEqual([["hooks"], ["mailboxes"]]);
    const fired = create(WatchEventsResponseSchema, { seq: 5n, type: "hook_event.fired", entity: { case: "hookEvent", value: { id: "he_1", hookId: "hk_1" } } });
    expect(staleKeys(fired)).toEqual([["hookEvents", "hk_1"], ["hooks"]]);
  });

  it("refreshes the updates, the unseen count and the tools' versions when something changed (DECISIONS 149)", () => {
    const ev = create(WatchEventsResponseSchema, {
      seq: 7n,
      type: "update.recorded",
      entity: { case: "update", value: { provider: "hermes", kind: UpdateKind.VERSION, from: "1.1.0", to: "1.2.0" } },
    });
    expect(staleKeys(ev)).toEqual([["updates"], ["snapshot"], ["providers"]]);
    // Marking them seen sends no entity: the snapshot's count refreshes.
    expect(staleKeys(create(WatchEventsResponseSchema, { seq: 8n, type: "updates.seen" }))).toEqual([["snapshot"]]);
  });

  it("refreshes the thread and the snapshot when a run changes", () => {
    const r = run("blog", { id: "r1", opened: today(8, 0) });
    const ev = create(WatchEventsResponseSchema, { seq: 5n, type: "run.updated", entity: { case: "run", value: r } });
    expect(staleKeys(ev)).toEqual([["runs", "hermes:blog"], ["run", "r1"], ["snapshot"], ["outputs", "hermes:blog"], ["outputs", ""], ["threadSearch", "hermes:blog"], ["agentTokens", "hermes:blog"], ["chats", "hermes:blog"]]);
  });

  it("refreshes an agent's chats when one opens or gets a name (DECISIONS 334)", () => {
    const ev = create(WatchEventsResponseSchema, { seq: 6n, type: "chat.opened", entity: { case: "chat", value: { botKey: "claude-duet:planner", id: "k7m2p4" } } });
    expect(staleKeys(ev)).toEqual([["snapshot"], ["chats", "claude-duet:planner"]]);
  });

  it("refreshes the snapshot for agents, asks, deadlines and providers", () => {
    const ev = create(WatchEventsResponseSchema, { seq: 6n, type: "bot.updated", entity: { case: "bot", value: bot("blog", BotHealth.WORKING) } });
    expect(staleKeys(ev)).toEqual([["snapshot"]]);
  });

  it("refreshes Connections too when a provider changes", () => {
    const ev = create(WatchEventsResponseSchema, { seq: 7n, type: "provider.updated", entity: { case: "provider", value: provider(ProviderHealth.DEGRADED, today(9)) } });
    expect(staleKeys(ev)).toEqual([["snapshot"], ["providers"]]);
  });

  it("refreshes the asks when an answer moves on", () => {
    const ev = create(WatchEventsResponseSchema, { seq: 8n, type: "action.delivered", entity: { case: "action", value: { clientRequestId: "c1", interruptId: "i1" } } });
    expect(staleKeys(ev)).toEqual([["snapshot"]]);
  });

  it("reads again the runs whose words landed in a run, so they link to it (DECISIONS 308)", () => {
    const read = (toBotKey: string, toRunId = "") => create(GetRunResponseSchema, { handedOff: [{ toBotKey, toRunId }] });
    const cached: [readonly unknown[], ReturnType<typeof read> | undefined][] = [
      [["run", "waiting"], read("claude-duet:planner")],
      [["run", "moved"], read("claude-duet:planner", "run_old")],
      [["run", "known"], read("claude-duet:planner", "run_new")],
      [["run", "elsewhere"], read("meta-muse:studio")],
      [["run", "loading"], undefined],
    ];
    const landed = create(SendStatusSchema, { botKey: "claude-duet:planner", runId: "run_new" });
    expect(handedRuns(cached, landed)).toEqual([["run", "waiting"], ["run", "moved"]]);
    expect(handedRuns(cached, create(SendStatusSchema, { botKey: "claude-duet:planner" }))).toEqual([]);
  });

  it("does nothing on a heartbeat and everything on a reset", () => {
    expect(staleKeys(create(WatchEventsResponseSchema, { heartbeat: true }))).toEqual([]);
    expect(staleKeys(create(WatchEventsResponseSchema, { reset: true }))).toBe("all");
  });
});

describe("useViewing", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  function Viewing({ botKey }: { botKey: string }) {
    useViewing(botKey);
    return null;
  }

  it("says the agent was opened once, then keeps it on screen without saying so", () => {
    vi.useFakeTimers();
    const calls: { botKeys: string[]; opened: boolean }[] = [];
    const data: SemperData = {
      ...demoData(today(9)),
      async setViewing(req) {
        calls.push({ botKeys: [...(req.botKeys ?? [])], opened: req.opened ?? false });
        return create(SetViewingResponseSchema, {});
      },
    };
    render(createElement(SemperProvider, { data, since: today(8), children: createElement(Viewing, { botKey: "hermes:blog" }) }));
    vi.advanceTimersByTime(45_000);
    expect(calls).toEqual([
      { botKeys: ["hermes:blog"], opened: true },
      { botKeys: ["hermes:blog"], opened: false },
      { botKeys: ["hermes:blog"], opened: false },
    ]);
  });
});
