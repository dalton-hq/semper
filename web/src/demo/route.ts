// Suggest on the demo source: a port of internal/route (DECISIONS
// 111), so plain Vite and the tests suggest what the daemon would. Rules only:
// a name decides on its own; else words shared with the profile, routine and
// deadline names (3 each, 1 when most agents share the word), recent runs and
// links (1 each, half after 7 days, at most 6) and a host named (2); shown
// past a floor of 3 and 40% of the top score, at most 3, ties by name.
import { timestampDate } from "@bufbuild/protobuf/wkt";
import type { Bot, Duty, Group, Run } from "../gen/semper/v1/semper_pb";

export interface DemoSuggestion {
  botKey: string;
  groupId: string;
  reasons: string[];
}

export interface DemoCatalog {
  /** Agents a send can reach now, in a stable order. */
  bots: readonly Bot[];
  duties: readonly Duty[];
  runs: readonly Run[];
  groups: readonly Group[];
  now: Date;
}

const DAY = 24 * 3_600_000;
const FLOOR = 3;
const SHARE = 0.4;
const MAX = 3;

const STOP = new Set(
  `the and for with from that this these those into onto about after before then than are was were been being has have had having
  does did doing done will would shall should can could may might must you your yours our ours ourselves they them their what who whom
  which when where why how all any some each every not but just also only very too out off over under again more most other such own
  same few nor yes now here there please let lets get got its it's him her his hers she one ones thing things anything something
  everything nothing someone anyone everyone agent agents bot bots semper ask tell need needs want wants know see look today tonight
  tomorrow yesterday morning evening night week weeks month day days monday tuesday wednesday thursday friday saturday sunday soon
  later asap quick quickly new last next first hey thanks thank`.split(/\s+/),
);

const HOSTS: Record<string, string> = {
  pr: "github.com",
  prs: "github.com",
  github: "github.com",
  repo: "github.com",
  commit: "github.com",
  linkedin: "linkedin.com",
  tweet: "x.com",
  twitter: "x.com",
  notion: "notion.so",
  figma: "figma.com",
  slack: "slack.com",
  linear: "linear.app",
  doc: "docs.google.com",
  docs: "docs.google.com",
  gdoc: "docs.google.com",
};

function flat(s: string): string {
  return s
    .toLowerCase()
    .replace(/[^\p{L}\p{N}]+/gu, " ")
    .trim();
}

function tokens(s: string): string[] {
  const f = flat(s);
  return f ? f.split(" ") : [];
}

function endsWithAny(w: string, ends: string[]): boolean {
  return ends.some((e) => w.endsWith(e));
}

/** The same rough stemmer as internal/route. */
export function stem(word: string): string {
  let w = word.replace(/'s$/, "");
  const n = w.length;
  if (n > 4 && w.endsWith("ies")) w = `${w.slice(0, -3)}y`;
  else if (n > 4 && w.endsWith("ied")) w = `${w.slice(0, -3)}y`;
  else if (w.endsWith("sses")) w = w.slice(0, -2);
  else if (n > 4 && w.endsWith("es") && endsWithAny(w.slice(0, -2), ["s", "x", "z", "ch", "sh"])) w = w.slice(0, -2);
  else if (n > 3 && w.endsWith("s") && !endsWithAny(w, ["ss", "us", "is"])) w = w.slice(0, -1);
  const m = w.length;
  if (m > 5 && w.endsWith("ing")) w = w.slice(0, -3);
  else if (m > 4 && w.endsWith("ed")) w = w.slice(0, -2);
  if (w.length >= 4 && w.endsWith("e")) w = w.slice(0, -1);
  return w;
}

function words(toks: readonly string[]): Set<string> {
  const out = new Set<string>();
  for (const t of toks) if ([...t].length >= 3 && !STOP.has(t)) out.add(stem(t));
  return out;
}

function clip(s: string): string {
  const one = s.split(/\s+/).join(" ").trim();
  if ([...one].length <= 80) return one;
  let cut = [...one].slice(0, 80).join("");
  const i = cut.lastIndexOf(" ");
  if (i > 40) cut = cut.slice(0, i);
  return `${cut.replace(/[ ,.;:]+$/, "")}…`;
}

const WEEKDAYS = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];
const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

function dayWords(at: Date, now: Date): string {
  const a = new Date(at.getFullYear(), at.getMonth(), at.getDate()).getTime();
  const b = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  const days = Math.round((b - a) / DAY);
  if (days <= 0) return "Today";
  if (days === 1) return "Yesterday";
  if (days < 7) return `On ${WEEKDAYS[at.getDay()]}`;
  return `On ${at.getDate()} ${MONTHS[at.getMonth()]}`;
}

function hostOf(url: string): string {
  try {
    return new URL(url).hostname.toLowerCase().replace(/^www\./, "");
  } catch {
    return "";
  }
}

/** Up to 3 suggestions, best first, and a note when there are none. */
export function demoSuggest(text: string, c: DemoCatalog): { suggestions: DemoSuggestion[]; note: string } {
  let t = text.trim();
  if (t.toLowerCase().startsWith("/ask")) t = t.slice(4).trim();
  const raw = tokens(t);
  const want = words(raw);

  // A name decides on its own, in the order the text names them.
  const hay = ` ${flat(t)} `;
  const named: { at: number; s: DemoSuggestion }[] = [];
  const find = (name: string) => {
    const n = flat(name);
    return [...n].length < 2 ? -1 : hay.indexOf(` ${n} `);
  };
  for (const g of c.groups) {
    const at = find(g.name);
    if (!g.archived && at >= 0) named.push({ at, s: { botKey: "", groupId: g.id, reasons: [`You named ${g.name}`] } });
  }
  for (const b of c.bots) {
    const at = find(b.name);
    if (at >= 0) named.push({ at, s: { botKey: b.botKey, groupId: "", reasons: [`You named ${b.name}`] } });
  }
  if (named.length > 0) return { suggestions: named.sort((a, b) => a.at - b.at).slice(0, MAX).map((x) => x.s), note: "" };
  if (want.size === 0) return { suggestions: [], note: "" };

  const hosts = new Set<string>();
  for (const m of t.match(/\b[a-z0-9-]+(?:\.[a-z0-9-]+)*\.[a-z]{2,}\b/gi) ?? []) hosts.add(m.toLowerCase().replace(/^www\./, ""));
  for (const tok of raw) if (HOSTS[tok]) hosts.add(HOSTS[tok]);

  const df = new Map<string, number>();
  for (const b of c.bots) for (const w of words(tokens(`${b.title} ${b.description}`))) df.set(w, (df.get(w) ?? 0) + 1);
  const n = c.bots.length;

  const scored = c.bots.flatMap((b) => {
    const pts = [0, 0, 0, 0, 0];
    const why = ["", "", "", "", ""];
    const desc = words(tokens(b.description));
    let inDesc = false;
    for (const w of words(tokens(`${b.title} ${b.description}`))) {
      if (!want.has(w)) continue;
      const d = df.get(w) ?? 0;
      pts[0]! += d >= 2 && d * 2 > n ? 1 : 3;
      inDesc ||= desc.has(w);
    }
    if (pts[0]! > 0) why[0] = inDesc ? `Its description: ${clip(b.description)}` : `Its title: ${clip(b.title)}`;
    const names = (list: string[], lead: string, i: number) => {
      const shared = new Set<string>();
      let first = "";
      for (const name of list) {
        let hit = false;
        for (const w of words(tokens(name))) if (want.has(w)) (shared.add(w), (hit = true));
        if (hit && !first) first = name;
      }
      if (shared.size > 0) (pts[i] = 3 * shared.size), (why[i] = lead + clip(first));
    };
    names(
      b.routines.map((r) => r.name),
      "Runs the routine ",
      1,
    );
    names(
      c.duties.filter((d) => d.botKey === b.botKey && !d.paused).map((d) => d.name),
      "Has the deadline ",
      2,
    );
    let newest: { text: string; at: Date } | undefined;
    const links: string[] = [];
    const seen = new Set<string>();
    const closed = c.runs
      .filter((r) => r.botKey === b.botKey && r.closedAt)
      .sort((x, y) => timestampDate(y.closedAt!).getTime() - timestampDate(x.closedAt!).getTime());
    for (const r of closed) {
      const at = timestampDate(r.closedAt!);
      const items = [{ text: r.summary, at }, ...r.artifacts.map((a) => ((links.push(a.url), { text: a.title, at })))];
      for (const it of items) {
        const age = c.now.getTime() - it.at.getTime();
        // Runs with the same summary count once (DECISIONS 111).
        const same = flat(it.text);
        if (!it.text || seen.has(same) || age > 14 * DAY || age < -3_600_000 || ![...words(tokens(it.text))].some((w) => want.has(w))) continue;
        seen.add(same);
        pts[3]! += age > 7 * DAY ? 0.5 : 1;
        if (!newest || it.at > newest.at) newest = it;
      }
    }
    pts[3] = Math.min(6, pts[3]!);
    if (newest) why[3] = `${dayWords(newest.at, c.now)}: ${clip(newest.text)}`;
    for (const h of hosts) {
      if (links.some((u) => hostOf(u) === h || hostOf(u).endsWith(`.${h}`))) {
        pts[4] = 2;
        why[4] = `Works on ${h}`;
        break;
      }
    }
    const total = pts.reduce((a, x) => a + x, 0);
    if (total === 0) return [];
    const reasons = [0, 1, 2, 3, 4]
      .filter((i) => pts[i]! > 0)
      .sort((x, y) => pts[y]! - pts[x]!)
      .slice(0, 2)
      .map((i) => why[i]!);
    return [{ b, total, reasons }];
  });
  scored.sort((x, y) => y.total - x.total || x.b.name.toLowerCase().localeCompare(y.b.name.toLowerCase()) || x.b.botKey.localeCompare(y.b.botKey));
  const top = scored[0]?.total ?? 0;
  const out = scored.filter((x) => x.total >= FLOOR && x.total >= SHARE * top).slice(0, MAX);
  return {
    suggestions: out.map((x) => ({ botKey: x.b.botKey, groupId: "", reasons: x.reasons })),
    note: out.length === 0 ? "No clear match. Pick agents yourself." : "",
  };
}
