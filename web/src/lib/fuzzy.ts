// Fuzzy matching for the jump list and the launcher's agent picker.

/** Matches when every typed letter appears in order: "mnn" finds muninn. */
export function fuzzyMatch(query: string, text: string): boolean {
  const q = query.trim().toLowerCase();
  if (q === "") return true;
  const t = text.toLowerCase();
  let i = 0;
  for (const ch of t) {
    if (ch === q[i]) i += 1;
    if (i === q.length) return true;
  }
  return false;
}

/**
 * How well a name matches, lower is better: 0 starts with the query, 1 a word
 * in it does, 2 contains it, 3 has its letters in order. Undefined: no match.
 */
export function matchRank(query: string, text: string): number | undefined {
  const q = query.trim().toLowerCase();
  if (q === "") return 0;
  const t = text.toLowerCase();
  if (t.startsWith(q)) return 0;
  if (t.split(/[\s\-_.]+/).some((w) => w.startsWith(q))) return 1;
  if (t.includes(q)) return 2;
  return fuzzyMatch(q, t) ? 3 : undefined;
}
