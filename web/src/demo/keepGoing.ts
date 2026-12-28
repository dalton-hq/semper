// Keep going in the demo (internal/api/keepgoing.go): the switch, the cap
// and the words, with the daemon's checks. The demo plays no loop: turning it
// on shows what Semper would do, and Stop and Stop all turn it off.
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  KeepGoingOff,
  KeepGoingSchema,
  SetKeepGoingRequestSchema,
  SetKeepGoingResponseSchema,
  type Bot,
  type KeepGoing,
  type WatchEventsResponse,
} from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { KEEP_GOING_CAP, KEEP_GOING_MAX_CAP } from "../lib/keepGoing";
import { isReported } from "../lib/official";

interface Options {
  emit: (type: string, entity: WatchEventsResponse["entity"]) => void;
  clock: () => Date;
  bots: () => readonly Bot[];
}

export function keepGoingDemo(o: Options) {
  const rows = new Map<string, KeepGoing>();

  const cannot = (b: Bot): string => {
    if (b.gone) return "This agent is gone.";
    if (b.isGroup) return "This is a group chat: turn Keep going on for one of its agents.";
    if (b.provider === "claude-desktop") return "Semper cannot send to this agent, so it cannot start its next task.";
    return "";
  };
  const rowOf = (b: Bot): KeepGoing => {
    const k = rows.get(b.botKey) ?? create(KeepGoingSchema, { botKey: b.botKey, cap: KEEP_GOING_CAP, timeZone: "UTC" });
    return create(KeepGoingSchema, { ...k, cannot: cannot(b), route: isReported(b.provider) ? "pickup" : "", on: k.on && !cannot(b) });
  };
  const put = (k: KeepGoing) => {
    rows.set(k.botKey, k);
    o.emit("keep_going.updated", { case: "keepGoing", value: k });
  };
  const off = (botKey: string, why: KeepGoingOff) => {
    const k = rows.get(botKey);
    if (k?.on) put(create(KeepGoingSchema, { ...k, on: false, off: why, changedAt: timestampFromDate(o.clock()) }));
  };

  const methods: Pick<SemperData, "setKeepGoing"> = {
    async setKeepGoing(req) {
      const r = create(SetKeepGoingRequestSchema, req);
      const b = o.bots().find((x) => x.botKey === r.botKey);
      if (!b) throw new ConnectError("That agent is not in Semper.", Code.NotFound);
      if (r.cap !== 0 && (r.cap < 1 || r.cap > KEEP_GOING_MAX_CAP)) {
        throw new ConnectError(`Pick a cap from 1 to ${KEEP_GOING_MAX_CAP} starts a day.`, Code.InvalidArgument);
      }
      const why = cannot(b);
      if (why && r.on) throw new ConnectError(why, Code.FailedPrecondition);
      const cur = rowOf(b);
      const next = create(KeepGoingSchema, {
        ...cur,
        cap: r.cap || cur.cap,
        timeZone: r.timeZone || cur.timeZone,
        on: r.on,
        off: KeepGoingOff.UNSPECIFIED,
        offDetail: "",
        changedAt: cur.on !== r.on ? timestampFromDate(o.clock()) : cur.changedAt,
      });
      put(next);
      return create(SetKeepGoingResponseSchema, { keepGoing: rowOf(b) });
    },
  };

  return {
    methods,
    /** Every agent's Keep going, as the snapshot has it. */
    all: (): KeepGoing[] => o.bots().map(rowOf),
    /** The person stopped this agent. */
    stopped: (botKey: string) => off(botKey, KeepGoingOff.STOP),
    /** Stop all: every agent off. */
    allOff: () => {
      for (const k of rows.keys()) off(k, KeepGoingOff.STOP_ALL);
    },
  };
}
