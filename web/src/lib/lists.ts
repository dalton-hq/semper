// Lists in the text you write (DECISIONS 191): "- " becomes a bullet as you
// type it, Shift+Enter on a list line starts the next item, and the lines of
// a list you sent show as a list.
// Plain text otherwise: your words are never read as markdown.

/** A change to a box's text: put `insert` in place of from..to; the caret goes after it. */
export interface ListEdit {
  from: number;
  to: number;
  insert: string;
}

/** "- ", "* ", "• ", "1. " or "1) " at the start of a line, after any indent. */
const MARKER = /^([ \t]*)(?:([-*•])|(\d{1,3})([.)]))[ \t]+/;

/** A line that is a list item with words in it. */
const ITEM = /^[ \t]*(?:[-*•]|(\d{1,3})[.)])[ \t]+(\S.*)$/;

/**
 * Shift+Enter in a box, with the caret (or a selection) at `start`..`end`.
 * On a list item, the new line starts the next item: the same bullet, or the
 * next number, at the same indent. On an empty item the marker goes and the
 * list ends. Undefined anywhere else: the key makes a plain new line.
 */
export function continueList(text: string, start: number, end: number): ListEdit | undefined {
  if (text.slice(start, end).includes("\n")) return undefined;
  const lineStart = text.lastIndexOf("\n", start - 1) + 1;
  const newline = text.indexOf("\n", start);
  const lineEnd = newline === -1 ? text.length : newline;
  const line = text.slice(lineStart, lineEnd);
  const m = MARKER.exec(line);
  if (!m || start - lineStart < m[0].length) return undefined;
  if (line.slice(m[0].length).trim() === "") return { from: lineStart, to: lineEnd, insert: "" };
  const [, indent = "", bullet, num, close] = m;
  const marker = bullet ?? `${Number(num) + 1}${close}`;
  return { from: start, to: end, insert: `\n${indent}${marker} ` };
}

/**
 * A space typed right after "-" or "*" at the start of a line: the marker
 * becomes a bullet, "• ", so the box shows the list as you write it. Cmd+Z
 * gives the dash back. Undefined anywhere else, and over a selection.
 */
export function startBullet(text: string, start: number, end: number): ListEdit | undefined {
  if (start !== end) return undefined;
  const lineStart = text.lastIndexOf("\n", start - 1) + 1;
  if (!/^[ \t]*[-*]$/.test(text.slice(lineStart, start))) return undefined;
  return { from: start - 1, to: start, insert: "• " };
}

export type ListBlock = { kind: "text"; text: string } | { kind: "list"; ordered: boolean; start: number; items: string[] };

/**
 * A message's text as plain text and lists, in order. Lines that start with a
 * bullet or a number make a list; a bullet line after a numbered one starts a
 * new list. With no list, the text comes back whole, exactly as written.
 */
export function listBlocks(text: string): ListBlock[] {
  const blocks: ListBlock[] = [];
  for (const line of text.split("\n")) {
    const m = ITEM.exec(line);
    const last = blocks.at(-1);
    if (!m) {
      if (last?.kind === "text") last.text += `\n${line}`;
      else blocks.push({ kind: "text", text: line });
      continue;
    }
    const ordered = m[1] !== undefined;
    const item = m[2]!.trimEnd();
    if (last?.kind === "list" && last.ordered === ordered) last.items.push(item);
    else blocks.push({ kind: "list", ordered, start: ordered ? Number(m[1]) : 1, items: [item] });
  }
  if (!blocks.some((b) => b.kind === "list")) return [{ kind: "text", text }];
  // A list stands on its own, so the blank lines around it go.
  return blocks.flatMap((b): ListBlock[] => {
    if (b.kind === "list") return [b];
    const t = b.text.replace(/^\n+|\n+$/g, "");
    return t === "" ? [] : [{ kind: "text", text: t }];
  });
}
