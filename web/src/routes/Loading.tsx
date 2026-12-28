import { Link } from "@tanstack/react-router";
import { ConnectError } from "@connectrpc/connect";

/** Shown until the data arrives: the view appears in one piece, never piece by piece. */
export function Loading() {
  return <p className="state-line">Reading your agents.</p>;
}

/** What failed and what to try (DESIGN 9). */
export function LoadError({ error }: { error: unknown }) {
  const reason = error instanceof ConnectError ? error.rawMessage : error instanceof Error ? error.message : "";
  return (
    <p role="alert" className="state-line">
      Semper could not load your agents{reason ? `: ${reason}` : ""}. Check that Semper is running, then reload the page.
    </p>
  );
}

/**
 * A page that broke while it was drawn. The sidebar stays, so
 * every other page is a click away. What went wrong is said in the program's
 * own words: they help whoever fixes it.
 */
export function Broken({ error, reset }: { error: unknown; reset?: () => void }) {
  const reason = error instanceof Error ? error.message : String(error);
  return (
    <div className="state-line" role="alert">
      <p>This page stopped working. Nothing is lost: your agents and what they said are still in Semper.</p>
      <p>What went wrong: {reason}</p>
      <p>
        <button type="button" className="button" onClick={() => reset?.()}>
          Try again
        </button>{" "}
        <Link to="/">Go to the Inbox</Link>
      </p>
    </div>
  );
}
