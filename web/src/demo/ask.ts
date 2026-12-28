// Ask Semper on the demo source: the daemon's rules (internal/ask) in short,
// over the demo night, in the browser's time zone. Same kinds, windows,
// titles and coverage line, so the box above the Inbox works on plain Vite.
import { create } from "@bufbuild/protobuf";
import { timestampDate, timestampFromDate } from "@bufbuild/protobuf/wkt";
import {
  AnswerRowSchema,
  DutyWindowState,
  InterruptKind,
  InterruptState,
  LocalAnswerSchema,
  RunSource,
  RunState,
  type AnswerRow,
  type Bot,
  type Duty,
  type Group,
  type Interrupt,
  type LocalAnswer,
  type Run,
} from "../gen/semper/v1/semper_pb";

export interface AskData {
  now: Date;
  bots: readonly Bot[];
  runs: readonly Run[];
  interrupts: readonly Interrupt[];
  duties: readonly Duty[];
  groups: readonly Group[];
  providers: readonly { name: string; lastRead: Date }[];
}

type Kind = "needs_you" | "since" | "stuck" | "working" | "agent" | "group" | "deadlines" | "made" | "find" | "unknown";

const H = 3_600_000;
const D = 24 * H;
const NOT_UNDERSTOOD = "Semper answers questions about what agents did and what needs you. It cannot answer this from what it has seen.";

const RE = {
  needs: /\b(needs? (me|my|you)|need me|for me|waiting (on|for) me|my attention|what do i need)\b/,
  deadlines: /\b(deadlines?|late|on time|miss(ed|es)?|overdue|go out|went out|due)\b/,
  stuck: /\b(stuck|blocked|failing|failed|fails?|broken|errors?|problems?|issues? with|wrong)\b/,
  working: /\b(working|busy|running|doing now|right now|at work|active now)\b/,
  made: /\b(ship(ped|s)?|made|built|created|published|posted|opened|prs?|pull requests?|links?|artifacts?|docs?|documents?)\b/,
  find: /^(anything|something|any news|news)\b.*\babout\b|^(find|search( for)?|look for|look up)\b|\bmentions? of\b/,
  since: /\b(what (did|has|have|was)|what happened|happened|did everyone|catch me up|recap|summary|summari[sz]e|update me|overnight|what.s new|how is|how are|how was|how did)\b/,
};

const STOP = new Set(
  `a an the and or of on in at to for from with about by is are was were be been being do does did done doing have has had what whats what's
  who which when where why how any anything something anyone everyone everybody all agents agent my me i you your it its it's this that these
  those there their them they find search look up mentions mention news show give please can could would will just still now today yesterday
  tonight morning week last past since hours hour days day overnight left deadline deadlines late missed miss misses due overdue go went out
  time so get got some much many`.split(/\s+/),
);

function midnight(d: Date): Date {
  return new Date(d.getFullYear(), d.getMonth(), d.getDate());
}

function weekStart(d: Date): Date {
  const m = midnight(d);
  return new Date(m.getFullYear(), m.getMonth(), m.getDate() - ((m.getDay() + 6) % 7));
}

function clock(d: Date): string {
  return `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
}

function dayClock(d: Date, now: Date): string {
  const days = Math.round((midnight(now).getTime() - midnight(d).getTime()) / D);
  if (days === 0) return `${clock(d)} today`;
  if (days === 1) return `${clock(d)} yesterday`;
  return `${d.toLocaleDateString("en-GB", { day: "numeric", month: "short" })} ${clock(d)}`;
}

function span(ms: number): string {
  if (ms < 60_000) return `${Math.floor(ms / 1000)} s`;
  if (ms < H) return `${Math.floor(ms / 60_000)} min`;
  return `${Math.floor(ms / H)} h`;
}

const toMs = (t: { seconds: bigint; nanos: number } | undefined) => (t ? timestampDate(t as Parameters<typeof timestampDate>[0]).getTime() : undefined);

interface Query {
  kind: Kind;
  start?: Date;
  end: Date;
  window: string;
  agents: string[];
  group?: Group;
  words: string[];
}

function parse(text: string, lastVisit: Date | undefined, d: AskData): Query {
  let t = text.trim();
  if (/^\/ask\b/i.test(t)) t = t.slice(4).trim();
  t = t.toLowerCase();
  const now = d.now;
  const q: Query = { kind: "unknown", end: now, window: "", agents: [], words: [] };
  if (!t) return q;
  const word = (name: string) => new RegExp(`(^|[^\\p{L}\\p{N}])${name.toLowerCase().replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}($|[^\\p{L}\\p{N}])`, "u");
  q.agents = d.bots.filter((b) => !b.gone && !b.isGroup && b.name && word(b.name).test(t)).map((b) => b.botKey);
  q.group = d.groups.find((g) => !g.archived && word(g.name).test(t));

  const visit = () => {
    const from = lastVisit && lastVisit < now ? lastVisit : new Date(now.getTime() - 12 * H);
    return { start: from, window: `Since you last looked (${dayClock(from, now)})` };
  };
  let w: { start: Date; window: string; end?: Date } | undefined;
  const hours = /\b(last|past) (?:(\d+|an?|one|two|three) ?)?(hours?|hrs?)\b/.exec(t);
  const days = /\b(last|past) (\d+|an?|one|two|three|seven) ?(days?)\b/.exec(t);
  const n = (s: string | undefined) => (!s || s === "a" || s === "an" || s === "one" ? 1 : ({ two: 2, three: 3, seven: 7 } as Record<string, number>)[s] ?? Number(s));
  if (/\b(overnight|since i left|since i last looked|since last time|while i was away|since my last visit)\b/.test(t)) w = visit();
  else if (hours) w = n(hours[2]) === 1 ? { start: new Date(now.getTime() - H), window: "Last hour" } : { start: new Date(now.getTime() - n(hours[2]) * H), window: `Last ${n(hours[2])} hours` };
  else if (days) w = { start: new Date(now.getTime() - Math.min(30, n(days[2])) * D), window: `Last ${Math.min(30, n(days[2]))} days` };
  else if (/\b(yesterday|last night)\b/.test(t)) w = { start: new Date(midnight(now).getTime() - D), window: "Yesterday", end: midnight(now) };
  else if (/\b(today|this morning|tonight)\b/.test(t)) w = { start: midnight(now), window: "Today" };
  else if (/\bthis week\b/.test(t)) w = { start: weekStart(now), window: "This week" };
  else if (/\blast week\b/.test(t)) w = { start: new Date(weekStart(now).getTime() - 7 * D), window: "Last week", end: weekStart(now) };

  if (RE.needs.test(t)) q.kind = "needs_you";
  else if (RE.deadlines.test(t)) q.kind = "deadlines";
  else if (RE.stuck.test(t)) q.kind = "stuck";
  else if (RE.working.test(t) && !w) q.kind = "working";
  else if (RE.made.test(t)) q.kind = "made";
  else if (RE.find.test(t)) q.kind = "find";
  else if (q.group) q.kind = "group";
  else if (q.agents.length > 0) q.kind = "agent";
  else if (RE.since.test(t) || w) q.kind = "since";
  if (q.kind === "since" && q.group) q.kind = "group";
  else if (q.kind === "since" && q.agents.length > 0) q.kind = "agent";

  if (["since", "agent", "group", "made"].includes(q.kind)) w ??= visit();
  else if (["deadlines", "find"].includes(q.kind)) w ??= { start: new Date(now.getTime() - 7 * D), window: "Last 7 days" };
  else w = undefined;
  if (w) {
    q.start = w.start;
    q.end = w.end ?? now;
    q.window = w.window;
  }
  if (["find", "deadlines", "unknown"].includes(q.kind)) {
    const names = new Set([...d.bots.flatMap((b) => b.name.toLowerCase().split(/\s+/)), ...d.groups.flatMap((g) => g.name.toLowerCase().split(/\s+/))]);
    q.words = [...new Set(t.match(/[\p{L}\p{N}][\p{L}\p{N}'_-]*/gu) ?? [])].filter((x) => !STOP.has(x) && !names.has(x));
  }
  return q;
}

/** Answers a question from the demo night, like AskSemper does from Semper's own data. */
export function demoAsk(text: string, lastVisit: Date | undefined, d: AskData): LocalAnswer {
  const q = parse(text, lastVisit, d);
  const name = (k: string) => d.bots.find((b) => b.botKey === k)?.name ?? k;
  const scope = q.group ? new Set(q.group.members.map((m) => m.botKey)) : q.agents.length > 0 ? new Set(q.agents) : undefined;
  const inScope = (k: string) => !scope || scope.has(k);
  const inWindow = (ms: number | undefined) => ms !== undefined && q.start !== undefined && ms >= q.start.getTime() && ms <= q.end.getTime();
  const health = (k: string) => d.bots.find((b) => b.botKey === k)?.health ?? 0;
  const runRow = (r: Run) =>
    create(AnswerRowSchema, {
      botKey: r.botKey,
      text:
        r.state === RunState.WAITING_HUMAN ? (r.summary ? `Waits for you: ${r.summary}` : "Waits for you.") : r.summary || (r.closedAt ? "Ended without a report." : "Working, nothing said yet."),
      runId: r.id,
      runState: r.state,
      inferred: r.source !== RunSource.RECEIPT,
      health: health(r.botKey),
      at: r.closedAt ?? r.lastActivityAt,
    });
  const fold = (rows: AnswerRow[], key: (r: AnswerRow) => string) => {
    const out: AnswerRow[] = [];
    const at = new Map<string, number>();
    for (const r of rows) {
      const i = at.get(key(r));
      if (i !== undefined) out[i]!.count = Math.max(out[i]!.count, 1) + 1;
      else {
        at.set(key(r), out.length);
        out.push(r);
      }
    }
    return out;
  };
  const open = d.interrupts.filter((i) => i.state === InterruptState.OPEN || i.state === InterruptState.RESOLVING);
  const itText = (i: Interrupt) => {
    switch (i.kind) {
      case InterruptKind.MISSED_DUTY:
        return `Missed ${d.duties.find((x) => x.id === i.dutyId)?.name ?? i.dutyId}${i.dutyDueAt ? ` at ${clock(timestampDate(i.dutyDueAt))}` : ""}.`;
      case InterruptKind.FAILED_RUN:
        return `Failed: ${i.title || "it did not say why"}.`;
      case InterruptKind.QUESTION:
        return `Asks: ${i.title}`;
      default:
        return `Waits for you: ${i.ask?.prompt || i.title}${/[.?!]$/.test(i.ask?.prompt || i.title) ? "" : "."}`;
    }
  };
  const itRow = (i: Interrupt) => create(AnswerRowSchema, { botKey: i.botKey, text: itText(i), runId: i.runId, interruptId: i.id, health: health(i.botKey), at: i.createdAt });

  let rows: AnswerRow[] = [];
  let title = q.window;
  let empty = "";
  const lower = q.window ? q.window[0]!.toLowerCase() + q.window.slice(1) : "";
  switch (q.kind) {
    case "needs_you":
      title = "Needs you now";
      empty = "Nothing needs you.";
      rows = open.filter((i) => inScope(i.botKey)).map(itRow);
      break;
    case "since":
    case "agent":
    case "group": {
      title = q.kind === "agent" ? `${q.agents.map(name).join(" and ")}, ${lower}` : q.kind === "group" ? `${q.group!.name}, ${lower}` : q.window;
      empty = "No runs ended in this window.";
      const runs = d.runs.filter((r) => inScope(r.botKey) && (r.closedAt ? inWindow(toMs(r.closedAt)) : q.kind !== "since" && inWindow(toMs(r.lastActivityAt))));
      const end = (r: Run) => toMs(r.closedAt ?? r.lastActivityAt) ?? 0;
      const agents = [...new Set(runs.map((r) => r.botKey))].sort((a, b) => Math.max(...runs.filter((r) => r.botKey === b).map(end)) - Math.max(...runs.filter((r) => r.botKey === a).map(end)));
      for (const k of agents) {
        const mine = runs.filter((r) => r.botKey === k).sort((a, b) => Number(!a.closedAt) * -1 + Number(!b.closedAt) || end(b) - end(a));
        rows.push(...fold(mine.map(runRow), (r) => `${r.text}\u0000${r.runState}`));
      }
      break;
    }
    case "stuck": {
      title = "Stuck now";
      empty = "Nobody is stuck.";
      const rank = (i: Interrupt) => ({ [InterruptKind.APPROVAL]: 0, [InterruptKind.QUESTION]: 1, [InterruptKind.FAILED_RUN]: 2, [InterruptKind.MISSED_DUTY]: 3 })[i.kind as number] ?? 9;
      const best = new Map<string, Interrupt>();
      for (const i of open.filter((x) => x.kind !== InterruptKind.PROVIDER_DOWN && inScope(x.botKey))) {
        const cur = best.get(i.botKey);
        if (!cur || rank(i) < rank(cur)) best.set(i.botKey, i);
      }
      rows = [...best.values()].sort((a, b) => rank(a) - rank(b) || (toMs(a.createdAt) ?? 0) - (toMs(b.createdAt) ?? 0)).map(itRow);
      break;
    }
    case "working":
      title = "Working now";
      empty = "No agent is working right now.";
      rows = d.runs.filter((r) => r.state === RunState.RUNNING && inScope(r.botKey)).map(runRow);
      break;
    case "deadlines":
      title = `Deadlines, ${lower}`;
      empty = "No deadline came due in this window.";
      for (const duty of d.duties.filter((x) => inScope(x.botKey) && q.words.every((w) => `${x.name} ${x.id}`.toLowerCase().includes(w)))) {
        for (const w of duty.recentWindows) {
          const due = toMs(w.dueAt);
          if (!inWindow(due)) continue;
          const at = clock(new Date(due!));
          const text =
            w.state === DutyWindowState.MET ? `${duty.name}: on time (due ${at}).` : w.state === DutyWindowState.MISSED ? `${duty.name}: missed (due ${at}).` : `${duty.name}: marked as done (due ${at}).`;
          rows.push(create(AnswerRowSchema, { botKey: duty.botKey, text, runId: w.runId, health: health(duty.botKey), at: w.dueAt }));
        }
      }
      rows.sort((a, b) => (toMs(b.at) ?? 0) - (toMs(a.at) ?? 0));
      break;
    case "made":
      title = `Made, ${lower}`;
      empty = "Nothing with a link in this window.";
      for (const r of d.runs.filter((x) => x.closedAt && inWindow(toMs(x.closedAt)) && inScope(x.botKey))) {
        for (const a of r.artifacts) rows.push(create(AnswerRowSchema, { botKey: r.botKey, text: linkText(a.title, a.url), url: a.url, runId: r.id, runState: r.state, at: r.closedAt }));
      }
      rows = fold(
        rows.sort((a, b) => (toMs(b.at) ?? 0) - (toMs(a.at) ?? 0)),
        (r) => `${r.botKey}\u0000${r.url}`,
      );
      break;
    case "find":
    case "unknown": {
      if (q.kind === "find") {
        title = `Runs that mention ${q.words.join(" ")}, ${lower}`;
        empty = "No run mentions that.";
      } else {
        title = NOT_UNDERSTOOD;
        q.start = new Date(d.now.getTime() - 7 * D);
      }
      if (q.words.length > 0) {
        rows = d.runs
          .filter((r) => inWindow(toMs(r.lastActivityAt)) && inScope(r.botKey))
          .filter((r) => q.words.every((w) => `${r.summary} ${r.artifacts.map((a) => a.title).join(" ")}`.toLowerCase().includes(w)))
          .map(runRow);
      }
      break;
    }
  }
  const agents = d.bots.filter((b) => !b.gone && !b.isGroup && inScope(b.botKey)).length;
  const inferred = rows
    .filter((r) => r.inferred && r.runId && [RunState.SUCCEEDED, RunState.FAILED, RunState.SETTLED].includes(r.runState))
    .reduce((n, r) => n + Math.max(r.count, 1), 0);
  const coverage = [
    agents === 1 ? "From 1 agent." : `From ${agents} agents.`,
    inferred === 1 ? "1 run ended without a report, so Semper only has its first line." : inferred > 1 ? `${inferred} runs ended without a report, so Semper only has their first line.` : "",
    ...d.providers.map((p) => `${p.name} read ${span(d.now.getTime() - p.lastRead.getTime())} ago.`),
  ]
    .filter(Boolean)
    .join(" ");
  return create(LocalAnswerSchema, {
    kind: q.kind,
    title,
    rows: rows.slice(0, 50),
    coverage,
    understood: q.kind !== "unknown",
    empty,
    windowStart: q.start ? timestampFromDate(q.start) : undefined,
    windowEnd: q.start ? timestampFromDate(q.end) : undefined,
  });
}

/** How an answer names a link, as the daemon does (internal/ask): its title, else its host (no leading www.) and path. */
export function linkText(title: string, raw: string): string {
  if (title) return title;
  try {
    const u = new URL(raw);
    return u.host.replace(/^www\./, "") + u.pathname.replace(/\/$/, "");
  } catch {
    return raw;
  }
}
