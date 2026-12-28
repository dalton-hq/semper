import { DO_JOB } from "../lib/bots";
import { useSends } from "../lib/sends";

/** The page of a bot that was just made (DECISIONS 339): one click, and it does its job. */
export function NewOwnBot({ botKey, name }: { botKey: string; name: string }) {
  const sends = useSends(botKey);
  return (
    <div className="thread-empty">
      <h2>{name} is ready</h2>
      <p>Write to it below, or let it do its job once, now. Everything it does shows up here.</p>
      <button type="button" className="button button-primary" onClick={() => sends.send(DO_JOB)}>
        Do its job now
      </button>
    </div>
  );
}
