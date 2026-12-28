// What agents made and linked (DECISIONS 152): the words under each one, made
// apart from linked, and the mark of a tool or a site. Pure. The daemon names,
// folds and searches them (internal/outputs); the screens only show them.
import type { Output } from "../gen/semper/v1/semper_pb";
import { shownHost } from "./links";
import { artifactMeta } from "./runs";
import { TOOL_NAMES, type ToolId } from "./tools";

/**
 * Under an output's title: what it is and where it lives, and how many runs
 * linked it. A page and a post drafted for X need no host, but a report names
 * its own kinds, so the words hold only where the link does go there.
 */
export function outputMeta(o: Output): string {
  let what: string;
  if (o.kind === "draft_post" && ["x.com", "twitter.com"].includes(shownHost(o.url))) what = "Post drafted for X";
  else what = artifactMeta(o.kind, o.url) || o.host;
  return o.runs > 1 ? `${what}, in ${o.runs} runs` : what;
}

/** What the agent made (a report named it, or a drafted post) apart from what it linked, keeping the order. */
export function splitMade<T extends Pick<Output, "made">>(list: readonly T[]): { made: T[]; linked: T[] } {
  return { made: list.filter((o) => o.made), linked: list.filter((o) => !o.made) };
}

/** A facet's mark: a tool's glyph by kind, or a link for any other site (DECISIONS 173). */
export type FacetMark = { tool: ToolId } | { link: true };

export function facetMark(key: string): FacetMark {
  if (key in TOOL_NAMES) return { tool: key as ToolId };
  return { link: true };
}
