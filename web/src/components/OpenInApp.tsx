import { useId, useState } from "react";
import { platformFor } from "../lib/connections";
import { handoffFor } from "../lib/handoff";
import { ConnectionLogo } from "./ConnectionLogo";

/**
 * "Open in Grok Bot" and "Open in Claude" (DECISIONS 032, 064): opens the
 * agent, or the ask (entryId), in the provider's own app or site. Grok Bot's
 * link opens its app in the same window; Claude's pages open outside Semper,
 * in the workspace the key belongs to when Semper knows it (DECISIONS 103). A
 * provider without one (Hermes Agent) shows nothing; Grok Bot without a link
 * says where to go instead.
 */
export function OpenInApp({
  botKey,
  botName,
  entryId,
  workspace,
  appBotId,
  className = "button",
}: {
  botKey: string;
  botName: string;
  entryId?: string;
  workspace?: string;
  /** An agent that reports to Semper: its id in Grok Bot, from its share link (DECISIONS 175). */
  appBotId?: string;
  className?: string;
}) {
  const [shown, setShown] = useState(false);
  const id = useId();
  const h = handoffFor(botKey, botName, entryId, workspace, appBotId);
  if (!h) return null;
  const platform = platformFor(h.provider);
  const logo = platform ? <ConnectionLogo platform={platform} variant="inline" /> : null;
  if (h.href) {
    const outside = h.href.startsWith("https://");
    return (
      <a className={className} href={h.href} target={outside ? "_blank" : undefined} rel={outside ? "noopener noreferrer" : undefined}>
        {logo}
        {h.label}
      </a>
    );
  }
  return (
    <>
      <button type="button" className={className} aria-expanded={shown} aria-controls={id} onClick={() => setShown((s) => !s)}>
        {logo}
        {h.label}
      </button>
      <span id={id} className="hint" hidden={!shown}>
        {h.hint}
      </span>
    </>
  );
}
