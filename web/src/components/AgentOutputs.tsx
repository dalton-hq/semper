// What an agent made and linked, in its Details (DECISIONS 152): searchable,
// filtered by tool, made apart from linked, each opening where it lives and
// leading back to the run it came from.
import { useId, useState, type ReactNode } from "react";
import { Link } from "@tanstack/react-router";
import type { Bot, Output, OutputFacet } from "../gen/semper/v1/semper_pb";
import { useOutputs } from "../lib/data";
import { facetMark, outputMeta, splitMade } from "../lib/outputs";
import { toDate } from "../lib/proto";
import { runWhen } from "../lib/runs";
import { outputSource } from "../lib/sendTo";
import { shortWhen } from "../lib/time";
import { LinkMark } from "./LinkMark";
import { SendToButton } from "./SendTo";
import { KindIcon, ToolIcon } from "./ToolIcon";

/** How many of each group show at first, and how many more each Show more adds. */
const FIRST_MADE = 4;
const FIRST_LINKED = 8;
const MORE = 20;
/** The most the daemon sends at once (ListOutputs); a search finds older ones. */
const LIMIT = 500;
/** Facets shown before More. */
const FACETS = 6;

/**
 * An output's mark on a small tile: the mark its link shows everywhere
 * (LinkMark: a curated logo, its site's icon or a glyph). A
 * tool's filter has no link: its logo or glyph. The host or name is written beside it.
 */
export function OutputMark({ facet, url }: { facet: string; url?: string }) {
  const mark = facetMark(facet);
  const href = url ?? (facet.startsWith("site:") ? `https://${facet.slice("site:".length)}/` : "");
  return (
    <span className="output-mark" aria-hidden="true">
      {href ? <LinkMark href={href} /> : "tool" in mark ? <ToolIcon tool={mark.tool} /> : <KindIcon kind="link" />}
    </span>
  );
}

/** The facet an output belongs to, as the daemon keys facets. */
export function outputFacet(o: Pick<Output, "kind" | "tool" | "host">): string {
  return o.tool || `site:${o.host}`;
}

/** Where an output opens: the browser, through the app's link rules (a new window is the browser, never Semper's own). */
export function OutputOpen({ output, className, children }: { output: Output; className: string; children: ReactNode }) {
  return (
    <a className={className} href={output.url} target="_blank" rel="noopener noreferrer">
      {children}
    </a>
  );
}

function OutputRow({ output, now, bot }: { output: Output; now: Date; bot: Bot }) {
  const at = toDate(output.at);
  const when = at ? runWhen(at, now) : "";
  const short = at ? shortWhen(at, now) : "";
  return (
    <li className="output">
      <OutputMark facet={outputFacet(output)} url={output.url} />
      <div className="output-text">
        <OutputOpen output={output} className="output-title">
          {output.title}
        </OutputOpen>
        <span className="output-meta">{outputMeta(output)}</span>
        {output.context && output.context !== output.title ? <span className="output-context">{output.context}</span> : null}
        <SendToButton source={outputSource(bot, output)} className="text-action output-send" />
      </div>
      {output.runId ? (
        <Link className="output-run num" to="/run/$runId" params={{ runId: output.runId }} title={`Go to the run it came from, ${when}`} aria-label={`Go to the run, ${when}`}>
          {short}
        </Link>
      ) : null}
    </li>
  );
}

function Facets({ facets, picked, onPick }: { facets: readonly OutputFacet[]; picked: string; onPick: (key: string) => void }) {
  const [all, setAll] = useState(false);
  // The picked one always shows, even when it is past the first few.
  const shown = all ? facets : facets.filter((f, i) => i < FACETS || f.key === picked);
  const hidden = facets.length - shown.length;
  return (
    <div className="output-facets" role="group" aria-label="Filter by tool">
      <button type="button" className="output-facet" aria-pressed={picked === ""} onClick={() => onPick("")}>
        All
      </button>
      {shown.map((f) => (
        <button
          key={f.key}
          type="button"
          className="output-facet"
          aria-pressed={picked === f.key}
          aria-label={`${f.label}, ${f.count}`}
          onClick={() => onPick(picked === f.key ? "" : f.key)}
        >
          <OutputMark facet={f.key} />
          <span className="output-facet-label">{f.label}</span>
          <span className="output-facet-count num" aria-hidden="true">
            {f.count}
          </span>
        </button>
      ))}
      {hidden > 0 ? (
        <button type="button" className="output-facet output-facet-more" onClick={() => setAll(true)}>
          {hidden} more
        </button>
      ) : null}
    </div>
  );
}

/** One group, Made or Linked: its first few, and Show more for the rest the list has. */
function Group({ name, note, list, first, now, bot }: { name: string; note?: string; list: readonly Output[]; first: number; now: Date; bot: Bot }) {
  const [shown, setShown] = useState(first);
  if (list.length === 0) return null;
  const left = list.length - shown;
  return (
    <>
      <h4 className="outputs-group">{name}</h4>
      {note ? <p className="outputs-note">{note}</p> : null}
      <ul className="outputs-list" aria-label={name}>
        {list.slice(0, shown).map((o) => (
          <OutputRow key={o.url} output={o} now={now} bot={bot} />
        ))}
      </ul>
      {left > 0 ? (
        <button type="button" className="text-action outputs-more" onClick={() => setShown((n) => n + MORE)}>
          Show {Math.min(left, MORE)} more
        </button>
      ) : null}
    </>
  );
}

/**
 * The agent's outputs: a search box, the tools and sites to filter by, then
 * what it made (a report named it, a post it drafted) and
 * what it only linked in its words, each newest first.
 */
export function AgentOutputs({ bot, now }: { bot: Bot; now: Date }) {
  const [query, setQuery] = useState("");
  const [facet, setFacet] = useState("");
  const searchId = useId();
  const res = useOutputs({ botKey: bot.botKey, query, facet, limit: LIMIT });
  const list = res.data?.outputs ?? [];
  const total = res.data?.total ?? 0;
  const facets = res.data?.facets ?? [];
  const searching = query.trim() !== "" || facet !== "";
  // Nothing at all yet: one quiet line, no search.
  if (res.data && total === 0 && !searching) {
    return (
      <section className="about-section outputs" aria-label="Outputs">
        <h3>Outputs</h3>
        <p className="about-empty">Nothing yet. What it makes and links in its runs shows here.</p>
      </section>
    );
  }
  const { made, linked } = splitMade(list);
  // A new search starts each group at its first few again.
  const groupKey = `${query.trim()}\u0000${facet}`;
  return (
    <section className="about-section outputs" aria-label="Outputs">
      <h3>
        Outputs
        {res.data && !searching ? <span className="outputs-count num">{total}</span> : null}
      </h3>
      <label className="sr-only" htmlFor={searchId}>
        Search {bot.name}'s outputs
      </label>
      <input
        id={searchId}
        className="outputs-search"
        type="search"
        placeholder="Search titles, lines and sites"
        autoComplete="off"
        spellCheck={false}
        value={query}
        onChange={(e) => setQuery(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Escape" && query !== "") {
            e.preventDefault();
            e.stopPropagation();
            setQuery("");
          }
        }}
      />
      {facets.length > 1 || facet !== "" ? <Facets facets={facets} picked={facet} onPick={setFacet} /> : null}
      {res.isError ? (
        <p className="about-empty" role="alert">
          Semper could not read its outputs. Close Details and open it again.
        </p>
      ) : res.data && list.length === 0 ? (
        <p className="about-empty">Nothing matches.</p>
      ) : null}
      <Group key={`made-${groupKey}`} name="Made" list={made} first={FIRST_MADE} now={now} bot={bot} />
      <Group
        key={`linked-${groupKey}`}
        name="Linked"
        note="Links in its messages. It may only have pointed to them."
        list={linked}
        first={FIRST_LINKED}
        now={now}
        bot={bot}
      />
      {list.length < total ? (
        <p className="outputs-note">
          The newest {list.length} of {total}. Search to find older ones.
        </p>
      ) : null}
    </section>
  );
}
