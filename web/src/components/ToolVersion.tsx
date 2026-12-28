// A tool's version in Settings, Connections (DECISIONS 149): which version
// Semper reads and when it changed, or why it cannot say, and a link to the
// tool's own release notes. Semper fetches nothing from them (DECISIONS 150).
import { platformFor } from "../lib/connections";
import { useProviderStatus } from "../lib/data";
import { useNow } from "../lib/now";
import { versionLine } from "../lib/updates";

export function ToolVersion({ provider }: { provider: string | undefined }) {
  const status = useProviderStatus();
  const now = useNow();
  const p = provider ? status.data?.providers.find((x) => x.provider === provider) : undefined;
  const line = versionLine(p, now);
  if (!provider || !line) return null;
  const notes = platformFor(provider)?.releaseNotes;
  return (
    <p className="conn-meta conn-version num">
      {line}
      {notes && "href" in notes ? (
        <>
          {" "}
          <a href={notes.href} target="_blank" rel="noreferrer">
            Release notes
          </a>
        </>
      ) : null}
    </p>
  );
}
