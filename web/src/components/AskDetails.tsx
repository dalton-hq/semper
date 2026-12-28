import type { Detail } from "../gen/semper/v1/semper_pb";
import { detailWords } from "../lib/askBatch";

/** What an approval would run or send, line by line and never cut (DECISIONS 347). */
export function AskDetails({ details }: { details: readonly Detail[] }) {
  if (details.length === 0) return null;
  return (
    <dl className="ask-details">
      {details.map((d, i) => (
        <div key={`${d.key}-${i}`}>
          <dt>{detailWords(d.key)}</dt>
          <dd>{d.value || <span className="ask-details-empty">empty</span>}</dd>
        </div>
      ))}
    </dl>
  );
}
