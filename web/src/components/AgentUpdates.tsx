// An agent's own updates in its Details (DECISIONS 149): what changed in its
// setup, newest first, the last few, with a way to all of them. Nothing shows
// while nothing changed.
import { Link } from "@tanstack/react-router";
import type { Bot } from "../gen/semper/v1/semper_pb";
import { useSnapshot, useUpdates } from "../lib/data";
import { UpdateItem } from "./UpdateItem";

/** How many of an agent's updates its Details shows. */
const SHOWN = 5;

export function AgentUpdates({ bot, now }: { bot: Bot; now: Date }) {
  const list = useUpdates({ botKey: bot.botKey, limit: SHOWN });
  const snap = useSnapshot();
  const updates = list.data?.updates ?? [];
  if (updates.length === 0) return null;
  return (
    <section className="about-section" aria-labelledby="about-updates">
      <h3 id="about-updates">Updates</h3>
      <ul className="upd-list upd-list-compact">
        {updates.map((u) => (
          <UpdateItem key={u.id} update={u} bots={snap.data?.bots ?? []} now={now} inAgent />
        ))}
      </ul>
      <Link to="/updates" className="about-more">
        All updates
      </Link>
    </section>
  );
}
