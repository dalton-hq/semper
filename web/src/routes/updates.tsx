import { useEffect, useState } from "react";
import { Topbar } from "../components/Topbar";
import { UpdateItem } from "../components/UpdateItem";
import { useMarkUpdatesSeen, useProviderStatus, useSnapshot, useUpdates } from "../lib/data";
import { useNow } from "../lib/now";
import { newestSeq, updatesByDay } from "../lib/updates";
import { LoadError, Loading } from "./Loading";

/**
 * /updates (DECISIONS 149): what changed in the tools Semper connects to and
 * in each agent's setup, newest first, by day. Opening it marks everything
 * listed as seen; what was new keeps its word until the page closes.
 */
export function UpdatesRoute() {
  const list = useUpdates();
  const snap = useSnapshot();
  const status = useProviderStatus();
  const now = useNow();
  const mark = useMarkUpdatesSeen();
  // The seen mark as the page opened: what shows as new on this visit.
  const [seenAtOpen, setSeenAtOpen] = useState<bigint | undefined>(undefined);
  const data = list.data;
  const { mutate } = mark;
  useEffect(() => {
    if (!data || seenAtOpen !== undefined) return;
    setSeenAtOpen(data.seenThroughSeq);
    const newest = newestSeq(data.updates);
    if (newest > data.seenThroughSeq) mutate(newest);
  }, [data, seenAtOpen, mutate]);

  let content;
  if (list.isPending || snap.isPending) content = <Loading />;
  else if (list.isError) content = <LoadError error={list.error} />;
  else if (snap.isError) content = <LoadError error={snap.error} />;
  else if (list.data.updates.length === 0)
    content = (
      <div className="state-line">
        <p>Nothing has changed yet.</p>
        <p>When a tool updates or an agent's setup changes, Semper says so here.</p>
      </div>
    );
  else {
    const seen = seenAtOpen ?? list.data.seenThroughSeq;
    content = (
      <div className="column upd-page">
        <p className="upd-lead">What changed in the tools Semper reads and in your agents' setup. Messages and runs are in the Inbox and each thread.</p>
        {updatesByDay(list.data.updates, now).map((d) => (
          <section key={d.day} className="upd-day" aria-label={d.day}>
            <h2 className="upd-day-label">{d.day}</h2>
            <ul className="upd-list">
              {d.updates.map((u) => (
                <UpdateItem key={u.id} update={u} bots={snap.data.bots} providers={status.data?.providers} now={now} isNew={u.seq > seen} />
              ))}
            </ul>
          </section>
        ))}
      </div>
    );
  }
  return (
    <>
      <Topbar>
        <div className="topbar-name">
          <h1>Updates</h1>
        </div>
      </Topbar>
      <div className="view-scroll">{content}</div>
    </>
  );
}
