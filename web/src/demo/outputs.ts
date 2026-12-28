// What agents made and linked, on the demo source: the daemon's rules
// (internal/fact links.go, internal/outputs) in short, over the demo's runs
// and messages, so Details and the jump box work on plain Vite. A report's
// artifacts are made; the links in its agent's messages before the report
// (all of them in a run without one) are linked, with their words and line.
import { create } from "@bufbuild/protobuf";
import { timestampDate, timestampFromDate } from "@bufbuild/protobuf/wkt";
import {
  ListOutputsResponseSchema,
  MessageRole,
  OutputFacetSchema,
  OutputSchema,
  type ListOutputsRequest,
  type ListOutputsResponse,
  type Message,
  type Run,
} from "../gen/semper/v1/semper_pb";
import { TOOL_NAMES, toolFor, type ToolId } from "../lib/tools";

export interface OutputsData {
  runs: readonly Run[];
  messages: ReadonlyMap<string, readonly Message[]>;
}

interface Row {
  botKey: string;
  runId: string;
  url: string;
  kind: string;
  title: string;
  context: string;
  receipt: boolean;
  at: number;
}

const MD_LINK = /\[((?:[^[\]\\]|\\.|\[[^[\]]*\])*)\]\(\s*<?(https?:\/\/(?:[^\s<>()]|\([^\s<>()]*\))+)>?(?:\s+(?:"[^"]*"|'[^']*'))?\s*\)/g;
const BARE = /https?:\/\/[^\s<>"'(){}[\]`]+/g;
const LINK = new RegExp(`${MD_LINK.source}|${BARE.source}`, "g");
const PREFIX = /^\s*(?:(?:[-*+]|\d+[.)])\s+|>+\s*|#{1,6}\s+)*/;
const MARKS = /\*\*|__|~~|\*|`/g;

function shownAddress(raw: string): string {
  try {
    const u = new URL(raw);
    return `${u.host.replace(/^www\./, "")}${u.pathname}`.replace(/\/+$/, "");
  } catch {
    return raw.replace(/^https?:\/\//, "");
  }
}

function plainWords(s: string): string {
  return s.replace(/\\(.)/g, "$1").replace(/[[\]]/g, "").replace(MARKS, "").split(/\s+/).filter(Boolean).join(" ");
}

/** The links of a markdown text with their words and line (fact.Links, in short). */
export function linksIn(text: string): { url: string; title: string; context: string }[] {
  const out: { url: string; title: string; context: string }[] = [];
  for (const raw of text.split("\n")) {
    const line = raw.replace(PREFIX, "");
    const found: { url: string; title: string }[] = [];
    // One pass, so links keep the order they are written in.
    const plain = line.replace(LINK, (m: string, words: string | undefined, md: string | undefined) => {
      if (md !== undefined) {
        const w = plainWords(words ?? "");
        const bare = w === "" || /^https?:\/\//i.test(w) || (w.includes(".") && !w.includes(" ") && shownAddress(md).toLowerCase().startsWith(w.toLowerCase()));
        found.push({ url: md, title: bare ? "" : w });
        return bare ? shownAddress(md) : w;
      }
      const url = m.replace(/[.,;:!?*~]+$/, "");
      found.push({ url, title: "" });
      return shownAddress(url) + m.slice(url.length);
    });
    const context = plainWords(plain).slice(0, 200);
    for (const f of found) {
      const had = out.find((o) => o.url === f.url);
      if (!had) out.push({ ...f, context });
      else if (!had.title && f.title) Object.assign(had, { title: f.title, context });
    }
  }
  return out;
}

function draftedPost(raw: string): string {
  try {
    const u = new URL(raw);
    const h = u.host.replace(/^www\./, "");
    if ((h !== "x.com" && h !== "twitter.com") || (u.pathname !== "/intent/post" && u.pathname !== "/intent/tweet")) return "";
    return (u.searchParams.get("text") ?? "").split(/\s+/).filter(Boolean).join(" ");
  } catch {
    return "";
  }
}

function cut(s: string, n: number): string {
  if (s.length <= n) return s;
  const head = s.slice(0, n);
  const space = head.lastIndexOf(" ");
  return `${(space > n / 2 ? head.slice(0, space) : head).trim()}…`;
}

/** What a person reads for an artifact (outputs.Name, in short). */
export function nameOf(r: Pick<Row, "url" | "title" | "receipt">): string {
  let u: URL;
  try {
    u = new URL(r.url);
  } catch {
    return r.title || r.url;
  }
  const h = u.host.replace(/^www\./, "");
  const words = r.title.trim();
  const post = r.receipt ? "" : draftedPost(r.url);
  if (post) return cut(post, 120);
  const linear = h === "linear.app" ? /^\/[^/]+\/issue\/([A-Za-z][A-Za-z0-9]*-\d+)(?:\/([^/]+))?\/?$/.exec(u.pathname) : null;
  if (linear) {
    const id = linear[1]!.toUpperCase();
    if (!words || words.toUpperCase() === id) {
      if (!linear[2]) return id;
      const s = decodeURIComponent(linear[2]).replace(/[-_]+/g, " ").trim();
      return `${id}: ${s.charAt(0).toUpperCase()}${s.slice(1)}`;
    }
  }
  const gh = h === "github.com" ? /^\/([^/]+)\/([^/]+)\/(?:pull|issues)\/(\d+)\/?$/.exec(u.pathname) : null;
  if (gh && (!words || /^#?\d+$/.test(words))) return `${gh[1]}/${gh[2]}#${gh[3]}`;
  if (words) return words;
  const path = decodeURIComponent(u.pathname).replace(/^\/+|\/+$/g, "");
  return path ? `${h}/${path}` : h;
}

function madeKind(r: Row): [boolean, string] {
  if (r.receipt) return [true, r.kind];
  if (draftedPost(r.url)) return [true, "draft_post"];
  return [false, "link"];
}

function sameAddress(raw: string): string {
  try {
    const u = new URL(raw);
    return `${u.host.toLowerCase().replace(/^www\./, "")}${u.pathname.replace(/\/+$/, "")}${u.search}${u.hash}`;
  } catch {
    return raw;
  }
}

interface Folded {
  out: ReturnType<typeof create<typeof OutputSchema>>;
  hay: string;
}

function rowsOf(d: OutputsData, botKey: string): Row[] {
  const rows: Row[] = [];
  for (const run of d.runs) {
    if (botKey && run.botKey !== botKey) continue;
    const at = run.lastActivityAt ? timestampDate(run.lastActivityAt).getTime() : 0;
    const said = (d.messages.get(run.id) ?? []).filter((m) => m.role === MessageRole.BOT);
    if (run.receipt) {
      for (const a of run.receipt.artifacts) {
        rows.push({ botKey: run.botKey, runId: run.id, url: a.url, kind: a.kind, title: a.title, context: "", receipt: true, at });
      }
    }
    // A report comes with the run's last message; the links before it were already recorded.
    for (const m of run.receipt ? said.slice(0, -1) : said) {
      const mAt = m.at ? timestampDate(m.at).getTime() : at;
      for (const l of linksIn(m.text)) {
        // A report that names a link takes it over (DECISIONS 152).
        if (!rows.some((r) => r.runId === run.id && r.url === l.url)) {
          rows.push({ botKey: run.botKey, runId: run.id, url: l.url, kind: "link", title: l.title, context: l.context, receipt: false, at: mAt });
        }
      }
    }
  }
  return rows;
}

function collect(rows: Row[]): Folded[] {
  const groups = new Map<string, Row[]>();
  for (const r of rows) {
    const k = `${r.botKey}\u0000${sameAddress(r.url)}`;
    groups.set(k, [...(groups.get(k) ?? []), r]);
  }
  const out: Folded[] = [];
  for (const list of groups.values()) {
    list.sort((a, b) => b.at - a.at);
    const newest = list[0]!;
    const madeRow = list.find((r) => madeKind(r)[0]);
    const best = madeRow ?? list.find((r) => r.title) ?? newest;
    const [made, kind] = madeRow ? madeKind(madeRow) : [false, "link"];
    const title = nameOf(best);
    const tool: ToolId | undefined = toolFor(newest.url);
    let host = "";
    try {
      host = new URL(newest.url).host.replace(/^www\./, "");
    } catch {
      host = "";
    }
    let path = "";
    try {
      path = decodeURIComponent(new URL(newest.url).pathname);
    } catch {
      path = "";
    }
    const hay = [...list.flatMap((r) => [r.title, r.context]), title, host, path, path.replace(/[/\-_+.]/g, " "), tool ? TOOL_NAMES[tool] : "", kind.replace(/_/g, " ")]
      .join("\n")
      .toLowerCase();
    out.push({
      out: create(OutputSchema, {
        botKey: newest.botKey,
        url: newest.url,
        title,
        context: best.context || list.find((r) => r.context)?.context || "",
        tool: tool ?? "",
        host,
        kind,
        made,
        at: timestampFromDate(new Date(newest.at)),
        runId: newest.runId,
        runs: new Set(list.map((r) => r.runId)).size,
      }),
      hay,
    });
  }
  return out.sort(
    (a, b) =>
      (b.out.at ? timestampDate(b.out.at).getTime() : 0) - (a.out.at ? timestampDate(a.out.at).getTime() : 0) ||
      a.out.botKey.localeCompare(b.out.botKey) ||
      a.out.url.localeCompare(b.out.url),
  );
}

const TOOL_WORDS: Record<string, string> = {
  discord: "discord", figma: "figma", github: "github", gitlab: "gitlab", gmail: "gmail", calendar: "googlecalendar", drive: "googledrive",
  jira: "jira", linear: "linear", linkedin: "linkedin", notion: "notion", reddit: "reddit", slack: "slack", stripe: "stripe",
  telegram: "telegram", x: "x", twitter: "x", youtube: "youtube",
};

const STOP = new Set(
  "a an the that this these those about on in at to for from of with by and or my me i it its find show search where what which is was were one some any link links url agent agents made linked".split(" "),
);

function kindMatch(w: string, o: Folded["out"]): boolean {
  const is = (...k: string[]) => k.includes(o.tool) || k.includes(o.kind);
  const in_ = (tool: string, ...paths: string[]) => o.tool === tool && paths.some((p) => o.url.includes(p));
  switch (w.replace(/s$/, "")) {
    case "issue":
    case "bug":
    case "ticket":
      return is("issue") || in_("linear", "/issue/") || in_("jira", "/browse/") || in_("github", "/issues/") || in_("gitlab", "/issues/");
    case "pr":
    case "pull":
      return is("github_pr") || (o.tool === "github" && o.url.includes("/pull/"));
    case "post":
    case "tweet":
      // A kind is in the address too: a LinkedIn profile is not a post.
      return is("linkedin_post", "draft_post") || in_("x", "/status/") || in_("linkedin", "/posts/", "/feed/update/", "/pulse/") || in_("reddit", "/comments/");
    case "email":
    case "mail":
      return is("gmail", "email");
    case "doc":
    case "document":
    case "page":
      return is("googledocs", "notion", "doc");
    case "draft":
      return is("draft_post");
    case "thread":
      return is("gmail", "slack", "reddit", "x", "discord");
    default:
      return false;
  }
}

function facetKey(o: Folded["out"]): string {
  return o.tool || `site:${o.host}`;
}

function facetLabel(key: string): string {
  if (key.startsWith("site:")) return key.slice(5);
  return TOOL_NAMES[key as ToolId] ?? key;
}

/** ListOutputs on the demo source: the daemon's answer, in short. */
export function demoOutputs(req: ListOutputsRequest, d: OutputsData): ListOutputsResponse {
  const words: string[] = [];
  const tools: string[] = [];
  for (const raw of req.query.toLowerCase().match(/[^\s,;!?()"“”]+/g) ?? []) {
    const w = raw.replace(/^[.:'’-]+|[.:'’-]+$/g, "");
    if (!w || STOP.has(w) || words.includes(w) || tools.includes(TOOL_WORDS[w] ?? "")) continue;
    if (TOOL_WORDS[w]) tools.push(TOOL_WORDS[w]);
    else words.push(w);
  }
  const counts = new Map<string, number>();
  const named: Folded["out"][] = [];
  const rest: Folded["out"][] = [];
  for (const f of collect(rowsOf(d, req.botKey))) {
    const o = f.out;
    let inTool = false;
    const toolsOk = tools.every((t) => {
      if (o.tool === t) return (inTool = true);
      // A tool's name as a whole word: "x" is X, never the x in "example".
      const name = (TOOL_NAMES[t as ToolId] ?? t).toLowerCase().replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
      return new RegExp(`(^|[^\\p{L}\\p{N}])(${name}|${t})($|[^\\p{L}\\p{N}])`, "u").test(f.hay);
    });
    if (!toolsOk || !words.every((w) => f.hay.includes(w) || kindMatch(w, o))) continue;
    const k = facetKey(o);
    counts.set(k, (counts.get(k) ?? 0) + 1);
    if (req.facet && k !== req.facet) continue;
    (inTool ? named : rest).push(o);
  }
  const all = [...named, ...rest];
  const limit = req.limit > 0 ? Math.min(req.limit, 500) : 100;
  const facets = [...counts.entries()]
    .map(([key, count]) => create(OutputFacetSchema, { key, label: facetLabel(key), count }))
    .sort(
      (a, b) =>
        b.count - a.count ||
        Number(a.key.startsWith("site:")) - Number(b.key.startsWith("site:")) ||
        a.label.toLowerCase().localeCompare(b.label.toLowerCase()),
    );
  return create(ListOutputsResponseSchema, { outputs: all.slice(0, limit), facets, total: all.length });
}
