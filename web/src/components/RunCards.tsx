// What a run made, as cards that close it (DESIGN 7.3): a card per link, a
// page as its own card, and one card for a site that holds several, with a
// row each and the rest behind Show more (DECISIONS 170).
import { useId, useState } from "react";
import type { Artifact } from "../gen/semper/v1/semper_pb";
import { artifactKind, artifactWords, cardGroups, groupWords } from "../lib/runs";
import { LinkMark } from "./LinkMark";

/** Rows a group shows before Show more. A fold never hides one row alone. */
const ROWS = 5;

/** An artifact's tile: the mark its link shows everywhere (LinkMark, DECISIONS 195). The host is written beside it. */
function ArtifactMark({ url }: { url: string }) {
  return (
    <span className="artifact-mark" aria-hidden="true">
      <LinkMark href={url} />
    </span>
  );
}

function ArtifactCard({ a }: { a: Artifact }) {
  const words = artifactWords(a);
  return (
    <a className="artifact" href={a.url} target="_blank" rel="noopener noreferrer">
      <ArtifactMark url={a.url} />
      <span className="artifact-text">
        <span className="artifact-title">{words.title}</span>
        {words.meta ? <span className="artifact-meta">{words.meta}</span> : null}
      </span>
    </a>
  );
}

/** Several from one site: the site once, then a row each. A row says its kind only when the kinds differ. */
function ArtifactGroup({ cards }: { cards: readonly Artifact[] }) {
  const [open, setOpen] = useState(false);
  const id = useId();
  const words = groupWords(cards);
  const mixed = new Set(cards.map((c) => c.kind)).size > 1;
  const folds = cards.length > ROWS + 1;
  const shown = folds && !open ? cards.slice(0, ROWS) : cards;
  return (
    <div className="artifact-group">
      <div className="artifact-group-head">
        <ArtifactMark url={cards[0]!.url} />
        <span className="artifact-text">
          <span className="artifact-title">{words.title}</span>
          <span className="artifact-meta">{words.meta}</span>
        </span>
      </div>
      <ul id={id} className="artifact-rows" aria-label={`${words.title}, ${words.meta}`}>
        {shown.map((a) => {
          const kind = mixed ? artifactKind(a.kind) : "";
          return (
            <li key={a.url}>
              <a className="artifact-row" href={a.url} target="_blank" rel="noopener noreferrer">
                <span className="artifact-row-title">{artifactWords(a).title}</span>
                {kind ? <span className="artifact-row-kind">{kind}</span> : null}
              </a>
            </li>
          );
        })}
      </ul>
      {folds ? (
        <button type="button" className="artifact-more" aria-expanded={open} aria-controls={id} onClick={() => setOpen(!open)}>
          {open ? "Show fewer" : `Show ${cards.length - ROWS} more`}
        </button>
      ) : null}
    </div>
  );
}

interface Props {
  artifacts: readonly Artifact[];
  /** The cards are the report's; else they are links Semper found in the run's messages (DECISIONS 152). */
  reported: boolean;
}

export function RunCards({ artifacts, reported }: Props) {
  if (artifacts.length === 0) return null;
  const groups = cardGroups(artifacts);
  return (
    <ul className="artifacts" aria-label={reported ? "What it made" : "Links in its messages"}>
      {groups.map((g) => {
        const first = g[0]!;
        return g.length === 1 ? (
          <li key={first.url}>
            <ArtifactCard a={first} />
          </li>
        ) : (
          <li key={first.url} className="artifacts-wide">
            <ArtifactGroup cards={g} />
          </li>
        );
      })}
    </ul>
  );
}
