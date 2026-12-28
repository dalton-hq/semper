// One line of markdown as the words a person reads: the same rules as the
// daemon's fact.PlainLine, so a run's summary is found in its message.

/** Drops a line's marks and keeps its words: "**Done.** See `a.go`" is "Done. See a.go". */
export function plainLine(line: string): string {
  let s = line;
  for (;;) {
    const next = s.replace(/^(?:#{1,6}\s+|>\s?|[-*+]\s+|\d{1,3}[.)]\s+)/, "");
    if (next === s) break;
    s = next;
  }
  return s
    .replace(/!?\[([^\]]*)\]\([^)\s]*\)/g, "$1")
    .replace(/\*\*([^*]+)\*\*|__([^_]+)__/g, (_, a?: string, b?: string) => a ?? b ?? "")
    .replace(/(^|[\s(])\*([^*\s](?:[^*]*[^*\s])?)\*/g, "$1$2")
    .replace(/(^|[\s(])_([^_\s](?:[^_]*[^_\s])?)_([\s.,;:!?)]|$)/g, "$1$2$3")
    .replace(/`([^`]+)`/g, "$1")
    .replace(/\s{2,}/g, " ")
    .trim();
}
