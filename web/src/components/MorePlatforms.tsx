// More platforms (DECISIONS 280): the fold at the end of a list of platforms,
// in Settings, Connections, the first run, Rules and Usage. Closed to start
// with, a real button so the keyboard reaches it, with how many platforms it
// holds. The rows it holds stay in the same list, hidden while it is closed,
// so a row that leaves it (connected, on, or needing you) keeps what it had open.
import { moreLabel } from "../lib/connections";
import { ChevronGlyph } from "./Icons";

export function MoreToggle({ count, open, onToggle, controls }: {
  count: number;
  open: boolean;
  onToggle: () => void;
  /** The ids of the rows it shows and hides. */
  controls: readonly string[];
}) {
  return (
    <button type="button" className="more-platforms" aria-expanded={open} aria-controls={controls.join(" ")} onClick={onToggle}>
      <ChevronGlyph />
      {moreLabel(count)}
    </button>
  );
}

/** A row's id under the fold, unique to its list. */
export function foldedId(list: string, key: string): string {
  return `${list}-more-${key}`;
}
