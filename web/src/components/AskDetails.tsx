import { useLayoutEffect, useRef, useState } from "react";
import type { Detail } from "../gen/semper/v1/semper_pb";
import { detailWords } from "../lib/askBatch";

/**
 * What an approval would run or send, line by line and never cut (DECISIONS
 * 347). Long text scrolls, and a line under it says that there is more: a
 * scroll bar often hides, and a yes is for all of it (DECISIONS 408).
 */
export function AskDetails({ details }: { details: readonly Detail[] }) {
  const box = useRef<HTMLDListElement>(null);
  const [more, setMore] = useState(false);
  const [all, setAll] = useState(false);
  useLayoutEffect(() => {
    const el = box.current;
    if (!el) return;
    const look = () => setMore(el.scrollHeight > el.clientHeight + 1);
    look();
    if (typeof ResizeObserver === "undefined") return;
    const seen = new ResizeObserver(look);
    seen.observe(el);
    return () => seen.disconnect();
  }, [details]);
  if (details.length === 0) return null;
  return (
    <>
      <dl ref={box} className="ask-details" data-all={all ? "" : undefined}>
        {details.map((d, i) => (
          <div key={`${d.key}-${i}`}>
            <dt>{detailWords(d.key)}</dt>
            <dd>{d.value || <span className="ask-details-empty">empty</span>}</dd>
          </div>
        ))}
      </dl>
      {more && !all ? (
        <button type="button" className="text-action ask-details-more" onClick={() => setAll(true)}>
          There is more. Show all of it
        </button>
      ) : null}
    </>
  );
}
