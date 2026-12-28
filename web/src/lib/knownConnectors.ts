// Services whose MCP address Semper knows, so nobody has to look it up
// (DECISIONS 351). Each address is the service's own, published by it. Checked
// on 27 December 2026 with Semper's own connector code, without an account:
// the open ones listed their tools, the others asked for a sign-in that takes
// a new app. A service that takes only apps it knows is not here, unless it
// takes a token.

export interface KnownConnector {
  name: string;
  url: string;
  /** How it lets Semper in: its own sign-in, a token you paste, or nothing at all. */
  how: "sign-in" | "token" | "open";
  /** Where to get the token, in words. */
  where?: string;
}

export const KNOWN_CONNECTORS: readonly KnownConnector[] = [
  { name: "Linear", url: "https://mcp.linear.app/mcp", how: "sign-in" },
  { name: "Notion", url: "https://mcp.notion.com/mcp", how: "sign-in" },
  { name: "Atlassian", url: "https://mcp.atlassian.com/v1/mcp", how: "sign-in" },
  {
    name: "GitHub",
    url: "https://api.githubcopilot.com/mcp/",
    how: "token",
    where: "Make one on GitHub: Settings, Developer settings, Personal access tokens. Give it only what the bot needs.",
  },
  { name: "Sentry", url: "https://mcp.sentry.dev/mcp", how: "sign-in" },
  { name: "Stripe", url: "https://mcp.stripe.com", how: "sign-in" },
  { name: "Attio", url: "https://mcp.attio.com/mcp", how: "sign-in" },
  { name: "Granola", url: "https://mcp.granola.ai/mcp", how: "sign-in" },
  { name: "Airtable", url: "https://mcp.airtable.com/mcp", how: "sign-in" },
  { name: "ClickUp", url: "https://mcp.clickup.com/mcp", how: "sign-in" },
  { name: "monday.com", url: "https://mcp.monday.com/mcp", how: "sign-in" },
  { name: "Intercom", url: "https://mcp.intercom.com/mcp", how: "sign-in" },
  { name: "PostHog", url: "https://mcp.posthog.com/mcp", how: "sign-in" },
  { name: "Canva", url: "https://mcp.canva.com/mcp", how: "sign-in" },
  { name: "Exa web search", url: "https://mcp.exa.ai/mcp", how: "open" },
  { name: "DeepWiki", url: "https://mcp.deepwiki.com/mcp", how: "open" },
  { name: "Context7", url: "https://mcp.context7.com/mcp", how: "open" },
  { name: "Microsoft Learn", url: "https://learn.microsoft.com/api/mcp", how: "open" },
];

/** The service at this address, when Semper knows it. */
export function knownAt(url: string): KnownConnector | undefined {
  const bare = (s: string) => s.trim().replace(/\/+$/, "");
  return KNOWN_CONNECTORS.find((k) => bare(k.url) === bare(url));
}

/** What adding it asks of you, in one line. */
export function knownLine(k: KnownConnector): string {
  switch (k.how) {
    case "sign-in":
      return `${k.name} asks you to sign in, in your browser. You do that next.`;
    case "token":
      return `${k.name} needs a token. ${k.where ?? ""}`.trim();
    case "open":
      return `${k.name} is open to everyone: no sign-in and no token.`;
  }
}
