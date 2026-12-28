import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { ActionState, ActionStatusSchema, Verb } from "../gen/semper/v1/semper_pb";
import { verbFor, verbLine, verbsReducer, type LocalVerb } from "./verbs";

const t0 = new Date("2026-11-15T09:00:00Z");
const at = (s: number) => new Date(t0.getTime() + s * 1000);

function stop(phase: LocalVerb["phase"] = "holding"): LocalVerb {
  return { key: "stop:hermes:a1", verb: Verb.STOP, doing: "Stopping", clientRequestId: "c1", phase, at: t0, sendAt: at(5), error: "", note: "" };
}

const status = (state: ActionState, extra: { error?: string; note?: string; clientRequestId?: string } = {}) =>
  create(ActionStatusSchema, { clientRequestId: extra.clientRequestId ?? "c1", verb: Verb.STOP, state, error: extra.error ?? "", note: extra.note ?? "" });

describe("verbsReducer", () => {
  it("holds, releases, then follows the events and never steps back", () => {
    let list = verbsReducer([], { type: "start", verb: stop() });
    list = verbsReducer(list, { type: "status", status: status(ActionState.QUEUED), at: at(1) });
    expect(list[0]!.phase).toBe("holding"); // events never move a held one: it has not gone out
    list = verbsReducer(list, { type: "release", key: "stop:hermes:a1", at: at(5) });
    expect(list[0]).toMatchObject({ phase: "queued", sendAt: undefined });
    list = verbsReducer(list, { type: "status", status: status(ActionState.DELIVERED, { note: "Nothing was running." }), at: at(6) });
    expect(list[0]).toMatchObject({ phase: "delivered", note: "Nothing was running." });
    list = verbsReducer(list, { type: "status", status: status(ActionState.QUEUED), at: at(7) });
    expect(list[0]!.phase).toBe("delivered");
    list = verbsReducer(list, { type: "status", status: status(ActionState.REJECTED, { clientRequestId: "other" }), at: at(8) });
    expect(list[0]!.phase).toBe("delivered");
  });

  it("Undo takes back only a held verb", () => {
    let list = verbsReducer([], { type: "start", verb: stop() });
    list = verbsReducer(list, { type: "undo", key: "stop:hermes:a1" });
    expect(list).toEqual([]);
    list = verbsReducer([], { type: "start", verb: stop("queued") });
    expect(verbsReducer(list, { type: "undo", key: "stop:hermes:a1" })).toHaveLength(1);
  });

  it("a refused call is rejected with its reason, an unclear one unknown", () => {
    const list = verbsReducer([], { type: "start", verb: stop("queued") });
    expect(verbsReducer(list, { type: "failed", key: "stop:hermes:a1", error: "off in this build", definite: true, at: at(1) })[0]).toMatchObject({
      phase: "rejected",
      error: "off in this build",
    });
    expect(verbsReducer(list, { type: "failed", key: "stop:hermes:a1", error: "network", definite: false, at: at(1) })[0]!.phase).toBe("unknown");
  });

  it("one verb per thing: a new one replaces the last", () => {
    let list = verbsReducer([], { type: "start", verb: stop("rejected") });
    list = verbsReducer(list, { type: "start", verb: { ...stop(), clientRequestId: "c2" } });
    expect(list).toHaveLength(1);
    expect(verbFor(list, "stop:hermes:a1")!.clientRequestId).toBe("c2");
  });
});

describe("verbLine", () => {
  it("says what happened and never claims what Semper did not see", () => {
    expect(verbLine(stop("queued"), "Stop sent.", "Not stopped", "Grok Bot")).toBe("Stop sent. Waiting for Grok Bot.");
    expect(verbLine({ ...stop("delivered"), note: "Nothing was running." }, "Stop sent.", "Not stopped", "Grok Bot")).toBe("Grok Bot took it. Nothing was running.");
    expect(verbLine({ ...stop("rejected"), error: "agent is paused." }, "Stop sent.", "Not stopped", "Grok Bot")).toBe("Not stopped: agent is paused.");
    expect(verbLine(stop("unknown"), "Stop sent.", "Not stopped", "Grok Bot")).toMatch(/could not confirm/);
  });
});
