// Small builders for tests. Everything goes through create(), like real data.
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import {
  BotHealth,
  BotSchema,
  ChatKind,
  ChatSchema,
  GroupSchema,
  MemberState,
  NoteDeliveryState,
  NoteSchema,
  NoteScope,
  type Group,
  type Note,
  DutySchema,
  DutyWindowSchema,
  DutyWindowState,
  GetSnapshotResponseSchema,
  InterruptKind,
  InterruptSchema,
  InterruptState,
  MessageRole,
  MessageSchema,
  ProviderHealth,
  ProviderStatusSchema,
  RunSchema,
  RunSource,
  RunState,
  type Bot,
  type Chat,
  type Duty,
  type DutyWindow,
  type GetSnapshotResponse,
  type Interrupt,
  type Message,
  type ProviderStatus,
  type Run,
} from "../gen/semper/v1/semper_pb";

/** A local time on 13 Nov 2026, the day the tests pretend it is. */
export function today(hour: number, minute = 0, second = 0): Date {
  return new Date(2026, 10, 13, hour, minute, second);
}

/** A local time on 12 Nov 2026. */
export function yesterday(hour: number, minute = 0): Date {
  return new Date(2026, 10, 12, hour, minute);
}

export function minutesBefore(d: Date, minutes: number): Date {
  return new Date(d.getTime() - minutes * 60_000);
}

export const ts = timestampFromDate;

export function bot(name: string, health: BotHealth = BotHealth.IDLE, extra: Partial<Omit<Bot, "$typeName">> = {}): Bot {
  return create(BotSchema, {
    botKey: `hermes:${name}`,
    provider: "hermes",
    providerBotId: name,
    name,
    title: name,
    health,
    receiptCompliance: -1,
    ...extra,
  });
}

interface RunOpts {
  id?: string;
  state?: RunState;
  source?: RunSource;
  summary?: string;
  opened: Date;
  closed?: Date;
  last?: Date;
  partial?: boolean;
}

let runSeq = 0;

export function run(botName: string, o: RunOpts): Run {
  runSeq += 1;
  const state = o.state ?? RunState.SUCCEEDED;
  const open = state === RunState.RUNNING || state === RunState.SENDING || state === RunState.WAITING_HUMAN;
  const closed = open ? undefined : (o.closed ?? o.opened);
  return create(RunSchema, {
    id: o.id ?? `run-${botName}-${runSeq}`,
    botKey: `hermes:${botName}`,
    state,
    source: o.source ?? (state === RunState.SETTLED ? RunSource.INFERRED : RunSource.RECEIPT),
    summary: o.summary ?? "Did the work",
    partial: o.partial ?? false,
    openedAt: ts(o.opened),
    lastActivityAt: ts(o.last ?? closed ?? o.opened),
    closedAt: closed ? ts(closed) : undefined,
    messageCount: 1,
  });
}

/** One of an agent's chats (DECISIONS 334); its newest run says when it was last active. */
export function chat(botName: string, id: string, title: string, o: { run?: Run; job?: boolean; runs?: number; writable?: boolean; last?: Date } = {}): Chat {
  const r = o.run ? create(RunSchema, { ...o.run, chatId: id }) : undefined;
  return create(ChatSchema, {
    botKey: `hermes:${botName}`,
    id,
    kind: o.job ? ChatKind.JOB : ChatKind.CHAT,
    title,
    openedAt: r?.openedAt,
    lastActivityAt: o.last ? ts(o.last) : r?.lastActivityAt,
    runCount: o.runs ?? (r ? 1 : 0),
    lastRun: r,
    writable: o.writable ?? !o.job,
  });
}

interface InterruptOpts {
  id?: string;
  kind: InterruptKind;
  state?: InterruptState;
  title?: string;
  created: Date;
  deadline?: Date;
  /** The provider gives up at the deadline (DECISIONS 273); without it the deadline is Semper's guess. */
  hard?: boolean;
  dutyDue?: Date;
  dutyId?: string;
  runId?: string;
  chatId?: string;
  resolvable?: boolean;
}

let intSeq = 0;

export function interrupt(botName: string, o: InterruptOpts): Interrupt {
  intSeq += 1;
  return create(InterruptSchema, {
    id: o.id ?? `int-${intSeq}`,
    kind: o.kind,
    state: o.state ?? InterruptState.OPEN,
    botKey: `hermes:${botName}`,
    runId: o.runId ?? "",
    chatId: o.chatId ?? "",
    dutyId: o.dutyId ?? "",
    title: o.title ?? "",
    createdAt: ts(o.created),
    deadlineAt: o.deadline ? ts(o.deadline) : undefined,
    deadlineHard: o.hard ?? false,
    dutyDueAt: o.dutyDue ? ts(o.dutyDue) : undefined,
    resolvable: o.resolvable ?? false,
  });
}

export function windowAt(due: Date, state: DutyWindowState): DutyWindow {
  return create(DutyWindowSchema, { dueAt: ts(due), state });
}

export function duty(botName: string, id: string, name: string, windows: DutyWindow[], extra: Partial<Omit<Duty, "$typeName">> = {}): Duty {
  return create(DutySchema, {
    id,
    botKey: `hermes:${botName}`,
    name,
    schedule: "30 8 * * *",
    timeZone: "Asia/Jerusalem",
    recentWindows: windows,
    ...extra,
  });
}

export function message(runId: string, entryId: string, role: MessageRole, text: string, at: Date, extra: Partial<Omit<Message, "$typeName">> = {}): Message {
  return create(MessageSchema, { entryId, runId, role, text, at: ts(at), ...extra });
}

export function provider(health: ProviderHealth, lastPoll: Date, extra: Partial<Omit<ProviderStatus, "$typeName">> = {}): ProviderStatus {
  return create(ProviderStatusSchema, {
    provider: "hermes",
    health,
    lastPollAt: ts(lastPoll),
    lastOkAt: ts(lastPoll),
    credentialSource: "keychain",
    ...extra,
  });
}

interface SnapOpts {
  chats?: Chat[];
  bots?: Bot[];
  runs?: Run[];
  interrupts?: Interrupt[];
  duties?: Duty[];
  providers?: ProviderStatus[];
  groups?: Group[];
  notes?: Note[];
  /** Every agent a send to everyone could reach: [name, state, why]. */
  everyone?: [string, MemberState, string][];
  /** Stars in the order starred: an agent's name, or "group:<id>". */
  favorites?: string[];
  now?: Date;
}

/** A saved group of the named agents, each ready unless a state is given. */
export function group(id: string, name: string, members: (string | [string, MemberState, string])[], extra: Partial<Omit<Group, "$typeName" | "members">> = {}): Group {
  return create(GroupSchema, {
    id,
    name,
    version: `${id}-v1`,
    members: members.map((m) =>
      typeof m === "string"
        ? { botKey: `hermes:${m}`, state: MemberState.READY, why: "" }
        : { botKey: `hermes:${m[0]}`, state: m[1], why: m[2] },
    ),
    ...extra,
  });
}

/** A pinned note; deliveries are [agent name, state, at]. */
export function note(
  id: string,
  text: string,
  pinned: Date,
  extra: Partial<Omit<Note, "$typeName" | "deliveries">> & { deliveries?: [string, NoteDeliveryState, Date][] } = {},
): Note {
  const { deliveries = [], ...rest } = extra;
  return create(NoteSchema, {
    id,
    text,
    scope: NoteScope.EVERYONE,
    pinnedAt: ts(pinned),
    approxTokens: Math.ceil(text.length / 4),
    deliveries: deliveries.map(([name, state, at]) => ({ botKey: `hermes:${name}`, how: "message", state, at: ts(at) })),
    ...rest,
  });
}

/** Splits runs into recent (closed) and open, like the daemon does. */
export function snapshot(o: SnapOpts): GetSnapshotResponse {
  const runs = o.runs ?? [];
  const isOpen = (r: Run) => r.closedAt === undefined;
  return create(GetSnapshotResponseSchema, {
    seq: 1n,
    bots: o.bots ?? [],
    interrupts: o.interrupts ?? [],
    recentRuns: runs.filter((r) => !isOpen(r)),
    openRuns: runs.filter(isOpen),
    duties: o.duties ?? [],
    providers: o.providers ?? [],
    groups: o.groups ?? [],
    notes: o.notes ?? [],
    everyone: (o.everyone ?? []).map(([name, state, why]) => ({ botKey: `hermes:${name}`, state, why })),
    chats: o.chats ?? [],
    favorites: (o.favorites ?? []).map((f, i) => ({
      ...(f.startsWith("group:") ? { groupId: f.slice("group:".length) } : { botKey: `hermes:${f}` }),
      starred: true,
      starredAt: ts(new Date(2026, 10, 12, 9, i)),
    })),
    serverTime: o.now ? ts(o.now) : undefined,
  });
}

export { BotHealth, DutyWindowState, InterruptKind, InterruptState, MemberState, MessageRole, NoteDeliveryState, NoteScope, ProviderHealth, RunSource, RunState };
