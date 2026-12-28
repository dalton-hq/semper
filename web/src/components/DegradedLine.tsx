import type { ProviderStatus } from "../gen/semper/v1/semper_pb";
import { providerProblem } from "../lib/connections";

interface Props {
  providers: readonly ProviderStatus[];
  /** Sends a retry. Without it, Retry is shown but disabled. */
  onRetry?: (provider: string) => void;
}

/** One notice at the top of the Inbox when a provider is degraded. */
export function DegradedLine({ providers, onRetry }: Props) {
  const bad = providers.flatMap((p) => {
    const text = providerProblem(p);
    return text ? [{ p, text }] : [];
  });
  if (bad.length === 0) return null;
  return (
    <div role="status">
      {bad.map(({ p, text }) => (
        <div key={p.provider} className="notice">
          <p>{text}</p>
          <button type="button" className="button" disabled={!onRetry} onClick={() => onRetry?.(p.provider)}>
            Retry
          </button>
        </div>
      ))}
    </div>
  );
}
