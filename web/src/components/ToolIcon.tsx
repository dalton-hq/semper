// Service glyphs and marks (DESIGN 8.3.1, DECISIONS 040, 173, 185, 187, 188).
//
// A link to a service Semper's owner chose to mark shows that service's logo:
// GitHub, Linear, Gmail, Google Docs, Google Drive, Slack, LinkedIn, X and
// Notion. Every other service shows Semper's own glyph for the kind of thing
// it holds (mail, an issue, a document, code, chat, a web page, a link), with
// its name or the link's host written beside it. A logo and a glyph sit in
// the same 14 px box, in the same place: no service is shown larger than
// another. Glyphs share the grid and pen of components/Icons.tsx: 16 px,
// 1.5 px strokes in currentColor, round caps and joins, 2 px corners
// (DECISIONS 176). Icons.test.tsx checks each kind.
//
// A mark is its file as it was fetched, in its own colors, shown as an image:
// the colors inside a logo are the logo, not Semper's UI colors (DECISIONS
// 188). Nothing here redraws, masks or recolors one. A mark that is dark
// throughout (GitHub, Linear, X) has its owner's light version for a dark
// surface; a colored one is the same file on both themes.
//
// To add a mark: put its file, unchanged, under assets/marks (its owner's
// own file where a download works, else a CC0 or public-domain set's file),
// list it in testdata/logos/permitted.json with its source, SHA-256 and
// basis, add it to PERMITTED_TOOL_MARKS, its notice to THIRD_PARTY_NOTICES.md
// and a DECISIONS line. Provider marks belong in lib/connections.ts.
import { TOOL_KINDS, TOOL_NAMES, type ToolId, type ToolKind } from "../lib/tools";
// Emitted as files, never inlined, so the built app can be checked against the list.
import githubOnLight from "../assets/marks/github/GitHub_Invertocat_Black.svg?no-inline";
import githubOnDark from "../assets/marks/github/GitHub_Invertocat_White.svg?no-inline";
import linearOnLight from "../assets/marks/linear/logo-dark.svg?no-inline";
import linearOnDark from "../assets/marks/linear/logo-light.svg?no-inline";
import xOnLight from "../assets/marks/wikimedia/X_logo_2023.svg?no-inline";
import xOnDark from "../assets/marks/wikimedia/X_logo_2023_(white).svg?no-inline";
import gmail from "../assets/marks/google/gmail_2020q4/192px.svg?no-inline";
import googledocs from "../assets/marks/google/docs_2020q4/192px.svg?no-inline";
import googledrive from "../assets/marks/google/drive_2020q4/192px.svg?no-inline";
import linkedin from "../assets/marks/linkedin/LI-In-Bug.png?no-inline";
import notion from "../assets/marks/gilbarbara/notion-icon.svg?no-inline";
import slack from "../assets/marks/gilbarbara/slack-icon.svg?no-inline";

/** Each kind's strokes on the 16 px grid. */
export const KIND_GLYPHS: Record<ToolKind, readonly string[]> = {
  // An envelope, as on an email draft.
  mail: ["M3.75 3.25h8.5a2 2 0 0 1 2 2v5.5a2 2 0 0 1-2 2h-8.5a2 2 0 0 1-2-2v-5.5a2 2 0 0 1 2-2z", "m2.5 4.75 5.5 4 5.5-4"],
  // A ticket with a perforation.
  issue: [
    "M3.75 3.75h8.5a2 2 0 0 1 2 2v.75a1.5 1.5 0 0 0 0 3v.75a2 2 0 0 1-2 2h-8.5a2 2 0 0 1-2-2v-.75a1.5 1.5 0 0 0 0-3v-.75a2 2 0 0 1 2-2z",
    "M10.25 5.75v.5M10.25 7.75v.5M10.25 9.75v.5",
  ],
  // A sheet with a folded corner and lines of text.
  document: ["M4.5 1.75h4.75l3.25 3.25v7.25a2 2 0 0 1-2 2h-6a2 2 0 0 1-2-2v-8.5a2 2 0 0 1 2-2z", "M9.25 1.75V4a1 1 0 0 0 1 1h2.25M5.25 8h5.5M5.25 10.75h3.5"],
  // Angle brackets around a slash.
  code: ["M5.5 4.5 2 8l3.5 3.5", "M10.5 4.5 14 8l-3.5 3.5", "M9 3.25 7 12.75"],
  // A speech bubble.
  chat: ["M3.75 2.75h8.5a2 2 0 0 1 2 2v5a2 2 0 0 1-2 2H7.5l-3 2.25v-2.25h-.75a2 2 0 0 1-2-2v-5a2 2 0 0 1 2-2z"],
  // A browser window: a page on the web.
  page: ["M3.75 2.75h8.5a2 2 0 0 1 2 2v6.5a2 2 0 0 1-2 2h-8.5a2 2 0 0 1-2-2v-6.5a2 2 0 0 1 2-2z", "M1.75 6h12.5", "M4 4.375h.01M5.75 4.375h.01"],
  // Two links of a chain.
  link: ["m6.75 9.25 2.5-2.5", "m7.25 4.75 1.1-1.1a2.65 2.65 0 0 1 3.75 3.75l-1.1 1.1", "m8.75 11.25-1.1 1.1a2.65 2.65 0 0 1-3.75-3.75l1.1-1.1"],
};

/** Why a mark shows: its owner's published rule, or common use without its approval. Empty: the kind's glyph shows. */
interface Basis {
  /** "owner's guideline <url>" or "common use, not approved by its owner", then the DECISIONS line. */
  basis: string;
}

/** One file that reads on both themes: a mark in its own colors. */
export interface MarkFile extends Basis {
  file: string;
}

/** A dark mark's pair: one file for a light surface and its light version for a dark one. */
export interface MarkFiles extends Basis {
  onLight: string;
  onDark: string;
}

/** A mark is its files, shown as images, as they are: never redrawn, recolored or masked. */
export type PermittedMark = MarkFile | MarkFiles;

const GUIDELINE = "owner's guideline";
const COMMON_USE = "common use, not approved by its owner (DECISIONS 187)";

/**
 * The services whose logo marks a link to them (DECISIONS 187, amending 173
 * and 185). GitHub's and Linear's owners publish rules that allow it. The
 * others show as apps commonly mark a link's host: their owners have not
 * approved it. Each in its own colors (DECISIONS 188), 14 px, the same place for
 * every one. Any other service keeps its kind's glyph.
 */
export const PERMITTED_TOOL_MARKS: Partial<Record<ToolId, PermittedMark>> = {
  github: { onLight: githubOnLight, onDark: githubOnDark, basis: `${GUIDELINE} https://brand.github.com/foundations/logo, read 2026-11-17 (DECISIONS 185)` },
  gmail: { file: gmail, basis: COMMON_USE },
  googledocs: { file: googledocs, basis: COMMON_USE },
  googledrive: { file: googledrive, basis: COMMON_USE },
  linear: { onLight: linearOnLight, onDark: linearOnDark, basis: `${GUIDELINE} https://linear.app/brand, read 2026-11-17 (DECISIONS 185)` },
  linkedin: { file: linkedin, basis: COMMON_USE },
  notion: { file: notion, basis: COMMON_USE },
  slack: { file: slack, basis: COMMON_USE },
  x: { onLight: xOnLight, onDark: xOnDark, basis: COMMON_USE },
};

function permittedMark(tool: ToolId): PermittedMark | undefined {
  const mark = PERMITTED_TOOL_MARKS[tool];
  return mark && mark.basis.trim() !== "" ? mark : undefined;
}

/** A mark's images: its one file, or its pair, each with the theme it is for (app.css shows one). */
function markImages(mark: PermittedMark): { src: string; theme?: "on-light" | "on-dark" }[] {
  if ("file" in mark) return [{ src: mark.file }];
  return [
    { src: mark.onLight, theme: "on-light" },
    { src: mark.onDark, theme: "on-dark" },
  ];
}

const STROKE_ATTRS = 'stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"';

/** A kind's glyph as markup, for HTML built outside React (bot text links), for a service when one is named. */
export function kindIconHtml(kind: ToolKind, tool?: ToolId): string {
  const paths = KIND_GLYPHS[kind].map((d) => `<path d="${d}" ${STROKE_ATTRS}/>`).join("");
  const named = tool ? ` data-tool="${tool}"` : "";
  return `<svg class="tool-icon"${named} data-kind="${kind}" viewBox="0 0 16 16" fill="none" aria-hidden="true" focusable="false">${paths}</svg>`;
}

/** A service's mark or glyph as markup, for HTML built outside React (bot text links). */
export function toolIconHtml(tool: ToolId): string {
  const mark = permittedMark(tool);
  if (!mark) return kindIconHtml(TOOL_KINDS[tool], tool);
  const imgs = markImages(mark)
    .map(({ src, theme }) => `<img${theme ? ` class="${theme}"` : ""} src="${src}" alt="" draggable="false">`)
    .join("");
  return `<span class="tool-icon tool-mark" data-tool="${tool}" data-mark="logo" aria-hidden="true">${imgs}</span>`;
}

interface KindProps {
  kind: ToolKind;
  /** The service it stands for, when there is one. */
  tool?: ToolId;
  /** The tool's name for screen readers, when it is not written next to the icon. */
  label?: string;
}

/** A kind's glyph, 14 px in the text color, for a site Semper has no name for or for a service. */
export function KindIcon({ kind, tool, label }: KindProps) {
  const a11y = label ? { role: "img", "aria-label": label } : { "aria-hidden": true as const };
  return (
    <svg className="tool-icon" data-tool={tool} data-kind={kind} viewBox="0 0 16 16" fill="none" focusable="false" {...a11y}>
      {KIND_GLYPHS[kind].map((d) => (
        <path key={d} d={d} stroke="currentColor" strokeWidth={1.5} strokeLinecap="round" strokeLinejoin="round" />
      ))}
    </svg>
  );
}

interface Props {
  tool: ToolId;
  /** The tool's name for screen readers, when it is not written next to the icon. */
  label?: string;
}

/** A service's mark where it has one, or the glyph of its kind. The same 14 px box either way. */
export function ToolIcon({ tool, label }: Props) {
  const mark = permittedMark(tool);
  if (!mark) return <KindIcon kind={TOOL_KINDS[tool]} tool={tool} label={label} />;
  const a11y = label ? { role: "img", "aria-label": label } : { "aria-hidden": true as const };
  // Its file, or its pair with the theme showing one (app.css).
  return (
    <span className="tool-icon tool-mark" data-tool={tool} data-mark="logo" {...a11y}>
      {markImages(mark).map(({ src, theme }) => (
        <img key={src} className={theme} src={src} alt="" draggable={false} />
      ))}
    </span>
  );
}

/** The glyph and the tool's name, for a row that names a service. */
export function ToolChip({ tool }: { tool: ToolId }) {
  return (
    <span className="tool-chip">
      <ToolIcon tool={tool} />
      {TOOL_NAMES[tool]}
    </span>
  );
}
