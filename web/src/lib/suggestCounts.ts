// How often Suggest missed, counted in this browser (DECISIONS
// 111): a suggestion added and taken off again, or an agent picked that the
// rules did not show. Only for sends where suggestions were shown. These
// counts are what the decision on a model waits for.

const KEY = "semper.suggestCounts";

export interface SuggestCounts {
  /** Sends from the box while suggestions were shown. */
  sends: number;
  /** Agents picked that were suggested. */
  taken: number;
  /** Suggestions taken off again, and agents picked that were not suggested. */
  missed: number;
}

const ZERO: SuggestCounts = { sends: 0, taken: 0, missed: 0 };

export function readSuggestCounts(): SuggestCounts {
  try {
    const raw = window.localStorage.getItem(KEY);
    const v = raw ? (JSON.parse(raw) as Partial<SuggestCounts>) : {};
    const n = (x: unknown) => (typeof x === "number" && Number.isFinite(x) && x >= 0 ? x : 0);
    return { sends: n(v.sends), taken: n(v.taken), missed: n(v.missed) };
  } catch {
    return { ...ZERO };
  }
}

/** Counts one send: the agents suggested for its text, the agents picked, and suggestions taken off before it went. */
export function countSend(suggested: readonly string[], picked: readonly string[], droppedSuggestions: number): void {
  if (suggested.length === 0 && droppedSuggestions === 0) return;
  const c = readSuggestCounts();
  const taken = picked.filter((k) => suggested.includes(k)).length;
  const next = { sends: c.sends + 1, taken: c.taken + taken, missed: c.missed + (picked.length - taken) + droppedSuggestions };
  try {
    window.localStorage.setItem(KEY, JSON.stringify(next));
  } catch {
    // Storage is blocked: the counts stay as they were.
  }
}

/** "Suggestions: 9 sends, 7 agents taken, 2 misses." */
export function suggestCountWords(c: SuggestCounts): string {
  if (c.sends === 0) return "No sends with suggestions yet.";
  const s = (n: number, one: string, many: string) => (n === 1 ? `1 ${one}` : `${n} ${many}`);
  return `${s(c.sends, "send", "sends")} with suggestions: ${s(c.taken, "agent taken", "agents taken")}, ${s(c.missed, "miss", "misses")}.`;
}
