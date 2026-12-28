// Tools by name and host (DESIGN 8.3.1): which service a link, an artifact
// or an ask is about, so the screens can name it and show its mark: the
// service's logo for the nine in components/ToolIcon.tsx (DECISIONS 187), else
// Semper's own glyph for its kind (DECISIONS 173). Pure. The daemon names tools from the same hosts
// (internal/outputs/tools.go); testdata/tools/hosts.json holds the cases both
// test against.


/** The services Semper knows by name. */
export type ToolId =
  | "discord"
  | "figma"
  | "github"
  | "gitlab"
  | "gmail"
  | "googlecalendar"
  | "googledocs"
  | "googledrive"
  | "googlesheets"
  | "jira"
  | "linear"
  | "linkedin"
  | "notion"
  | "reddit"
  | "slack"
  | "stripe"
  | "telegram"
  | "x"
  | "youtube";

export const TOOL_NAMES: Record<ToolId, string> = {
  discord: "Discord",
  figma: "Figma",
  github: "GitHub",
  gitlab: "GitLab",
  gmail: "Gmail",
  googlecalendar: "Google Calendar",
  googledocs: "Google Docs",
  googledrive: "Google Drive",
  googlesheets: "Google Sheets",
  jira: "Jira",
  linear: "Linear",
  linkedin: "LinkedIn",
  notion: "Notion",
  reddit: "Reddit",
  slack: "Slack",
  stripe: "Stripe",
  telegram: "Telegram",
  x: "X",
  youtube: "YouTube",
};

/**
 * What a service holds, for its glyph (DECISIONS 173): every service of a kind
 * without a mark of its own looks the same, and its name or host is written
 * beside it.
 */
export type ToolKind = "mail" | "issue" | "document" | "code" | "chat" | "page" | "link";

export const TOOL_KINDS: Record<ToolId, ToolKind> = {
  discord: "chat",
  figma: "document",
  github: "code",
  gitlab: "code",
  gmail: "mail",
  googlecalendar: "link",
  googledocs: "document",
  googledrive: "document",
  googlesheets: "document",
  jira: "issue",
  linear: "issue",
  linkedin: "page",
  notion: "document",
  reddit: "page",
  slack: "chat",
  stripe: "link",
  telegram: "chat",
  x: "page",
  youtube: "page",
};

interface HostRule {
  host: string;
  tool: ToolId;
  /** Only when the path starts with one of these. */
  paths?: string[];
  /** Never when the path starts with one of these. */
  notPaths?: string[];
}

// First match wins; a rule matches the host and any subdomain of it.
const HOSTS: HostRule[] = [
  { host: "github.com", tool: "github" },
  { host: "githubusercontent.com", tool: "github" },
  { host: "gitlab.com", tool: "gitlab" },
  { host: "linear.app", tool: "linear" },
  { host: "mail.google.com", tool: "gmail" },
  { host: "gmail.com", tool: "gmail" },
  { host: "calendar.google.com", tool: "googlecalendar" },
  { host: "docs.google.com", tool: "googlesheets", paths: ["/spreadsheets"] },
  { host: "docs.google.com", tool: "googledocs", paths: ["/document"] },
  { host: "sheets.google.com", tool: "googlesheets" },
  { host: "drive.google.com", tool: "googledrive" },
  { host: "notion.so", tool: "notion" },
  { host: "notion.site", tool: "notion" },
  { host: "notion.com", tool: "notion" },
  { host: "x.com", tool: "x" },
  { host: "twitter.com", tool: "x" },
  { host: "linkedin.com", tool: "linkedin" },
  { host: "slack.com", tool: "slack" },
  { host: "discord.com", tool: "discord" },
  { host: "discord.gg", tool: "discord" },
  { host: "figma.com", tool: "figma" },
  { host: "atlassian.net", tool: "jira", notPaths: ["/wiki"] },
  { host: "t.me", tool: "telegram" },
  { host: "telegram.org", tool: "telegram" },
  { host: "reddit.com", tool: "reddit" },
  { host: "redd.it", tool: "reddit" },
  { host: "youtube.com", tool: "youtube" },
  { host: "youtu.be", tool: "youtube" },
  { host: "stripe.com", tool: "stripe" },
];

/** A service Semper only recognizes (Settings, Usage, DECISIONS 183): its name, its glyph's kind, and the hosts that name it. */
export interface RecognizedTool {
  id: ToolId;
  name: string;
  kind: ToolKind;
  /** As the rules match them: a host and its subdomains, with a path when the rule needs one. */
  hosts: string[];
}

/**
 * Every service Semper names, from the same table that names links: Semper
 * never contacts them. In the order of TOOL_NAMES.
 */
export function recognizedTools(): RecognizedTool[] {
  return (Object.keys(TOOL_NAMES) as ToolId[]).map((id) => {
    const hosts: string[] = [];
    for (const r of HOSTS) {
      if (r.tool !== id) continue;
      const shown = r.paths ? r.paths.map((p) => `${r.host}${p}`) : [r.host];
      for (const h of shown) if (!hosts.includes(h)) hosts.push(h);
    }
    return { id, name: TOOL_NAMES[id], kind: TOOL_KINDS[id], hosts };
  });
}

// Names as people write them, squashed to letters and digits.
const NAMES: Record<string, ToolId> = {
  ...Object.fromEntries(Object.entries(TOOL_NAMES).map(([id, name]) => [name.toLowerCase().replace(/[^a-z0-9]/g, ""), id as ToolId])),
  twitter: "x",
  googledoc: "googledocs",
  googlesheet: "googlesheets",
  googlemail: "gmail",
};

function hostTool(raw: string): ToolId | undefined {
  let url: URL;
  try {
    url = new URL(/^[a-z][a-z0-9+.-]*:\/\//i.test(raw) ? raw : `https://${raw}`);
  } catch {
    return undefined;
  }
  const host = url.hostname.toLowerCase().replace(/^www\./, "");
  const path = url.pathname;
  const rule = HOSTS.find(
    (r) =>
      (host === r.host || host.endsWith(`.${r.host}`)) &&
      (!r.paths || r.paths.some((p) => path.startsWith(p))) &&
      !(r.notPaths ?? []).some((p) => path.startsWith(p)),
  );
  return rule?.tool;
}

/** The tool a URL, a host or a name is about: "https://github.com/a/b", "linear.app", "Slack". */
export function toolFor(urlOrName: string): ToolId | undefined {
  const s = urlOrName.trim();
  if (s === "") return undefined;
  // A URL or a bare host: a scheme, or a dot followed by letters.
  if (/^[a-z][a-z0-9+.-]*:\/\//i.test(s) || /^[a-z0-9-]+(\.[a-z0-9-]+)+(\/|$)/i.test(s)) return hostTool(s);
  return NAMES[s.toLowerCase().replace(/[^a-z0-9]/g, "")];
}

// How a service is written in a sentence. Names that are also plain words
// (Slack, Linear, Notion, Stripe) count only when capitalized, and X never does.
const MENTIONS: [RegExp, ToolId][] = [
  [/\bDiscord\b/g, "discord"],
  [/\bFigma\b/gi, "figma"],
  [/\bGitHub\b/gi, "github"],
  [/\bGitLab\b/gi, "gitlab"],
  [/\bGmail\b/gi, "gmail"],
  [/\bGoogle Calendar\b/gi, "googlecalendar"],
  [/\bGoogle Docs?\b/gi, "googledocs"],
  [/\bGoogle Drive\b/gi, "googledrive"],
  [/\bGoogle Sheets?\b/gi, "googlesheets"],
  [/\bJira\b/gi, "jira"],
  [/\bLinear\b/g, "linear"],
  [/\bLinkedIn\b/gi, "linkedin"],
  [/\bNotion\b/g, "notion"],
  [/\bReddit\b/gi, "reddit"],
  [/\bSlack\b/g, "slack"],
  [/\bStripe\b/g, "stripe"],
  [/\bTelegram\b/g, "telegram"],
  [/\bTwitter\b/g, "x"],
  [/\bYouTube\b/gi, "youtube"],
];

/** The services a sentence names, in the order they first appear, once each. */
export function toolsIn(text: string): ToolId[] {
  const found: { at: number; tool: ToolId }[] = [];
  for (const [re, tool] of MENTIONS) {
    re.lastIndex = 0;
    const m = re.exec(text);
    if (m && !found.some((f) => f.tool === tool)) found.push({ at: m.index, tool });
  }
  return found.sort((a, b) => a.at - b.at).map((f) => f.tool);
}
