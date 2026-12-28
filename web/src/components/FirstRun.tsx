import { useId } from "react";
import { Link } from "@tanstack/react-router";
import { CONNECTABLE, ConnectionList } from "./Connections";

/**
 * The first run (DESIGN 7.2): nothing is connected yet, so the Inbox offers
 * every platform Semper connects to, each with the same row as in Settings.
 * No provider comes first in how it looks. Someone with none of them makes a
 * bot of their own (DECISIONS 339): that offer stands above the list, because
 * under it an ordinary window does not show it (DECISIONS 362). So does the
 * shortest way in, one line for what already runs on this computer (386).
 */
export function FirstRun() {
  const titleId = useId();
  return (
    <section className="first-run" aria-labelledby={titleId}>
      <h2 className="first-run-title" id={titleId}>
        Nothing is connected yet
      </h2>
      <p className="settings-lead">Connect a platform and Semper starts reading its agents. You can change this later in Settings.</p>
      <div className="first-run-own">
        <p>
          <strong>No bot yet?</strong> Make one here. It runs in Semper, on this computer, with your own model.
        </p>
        <Link to="/bots/new" className="button">
          New bot
        </Link>
      </div>
      <div className="first-run-own">
        <p>
          <strong>Claude Code, Codex or code of your own on this computer?</strong> One line connects it. No key, no account.
        </p>
        <Link to="/bots/connect" className="button">
          Connect it
        </Link>
      </div>
      <ConnectionList platforms={CONNECTABLE} />
    </section>
  );
}
