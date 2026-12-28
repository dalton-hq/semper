import { useEffect, useId } from "react";
import { desktopBridge } from "../lib/desktop";
import { SIGNED_IN } from "../lib/session";

/**
 * A page without its half of the sign-in (DECISIONS 373): Semper serves the
 * app's files, and the app has nothing to show. The desktop app signs its
 * window in by itself; a browser signs in with semper open, and every open tab
 * goes on once one of them is signed in.
 */
export function SignedOut({ onSignedIn = () => window.location.reload() }: { onSignedIn?: () => void }) {
  const titleId = useId();
  const app = desktopBridge();
  useEffect(() => app?.signIn?.(), [app]);
  useEffect(() => {
    // Heard when another tab writes, never for this tab's own writes.
    const heard = (e: StorageEvent) => {
      if (e.key === SIGNED_IN && e.newValue) onSignedIn();
    };
    window.addEventListener("storage", heard);
    return () => window.removeEventListener("storage", heard);
  }, [onSignedIn]);
  return (
    <main className="signed-out" aria-labelledby={titleId}>
      <h1 className="first-run-title" id={titleId}>
        Sign in to Semper
      </h1>
      <p className="settings-lead">
        {app ? (
          "The app signs this window in by itself. If this stays, quit Semper and open it again."
        ) : (
          <>
            In a terminal, run <code>semper open</code>. This page goes on by itself once you are signed in.
          </>
        )}
      </p>
    </main>
  );
}
