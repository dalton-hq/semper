import type { Bot, Group, SuggestedTarget } from "../gen/semper/v1/semper_pb";
import { AgentMark } from "./AgentMark";

interface Props {
  suggestions: readonly SuggestedTarget[];
  bots: readonly Bot[];
  groups: readonly Group[];
  /** Agents already in the chips: their suggestion says so instead of Add. */
  picked: readonly string[];
  onAdd: (botKey: string) => void;
  /** A group named in the text: its page has the review a group send needs. */
  onOpenGroup: (groupId: string) => void;
}

/**
 * Suggested agents under the box (DECISIONS 111): found by rules,
 * each with why. Nothing is added until the person clicks Add, and nothing
 * is sent.
 */
export function Suggestions({ suggestions, bots, groups, picked, onAdd, onOpenGroup }: Props) {
  if (suggestions.length === 0) return null;
  return (
    <ul className="suggestions" aria-label="Suggested agents">
      {suggestions.map((s) => {
        if (s.groupId) {
          const g = groups.find((x) => x.id === s.groupId);
          if (!g) return null;
          return (
            <li key={s.groupId} className="suggestion">
              <span className="suggest-chip">
                Suggested: {g.name} ({g.members.length})
              </span>
              <span className="suggest-why">{reasonsLine(s.reasons)}</span>
              <button type="button" className="text-action" aria-label={`Open ${g.name} with your message`} onClick={() => onOpenGroup(g.id)}>
                Open
              </button>
            </li>
          );
        }
        const b = bots.find((x) => x.botKey === s.botKey);
        if (!b) return null;
        const added = picked.includes(b.botKey);
        return (
          <li key={s.botKey} className="suggestion">
            <span className="suggest-chip">
              <AgentMark bot={b} />
              Suggested: {b.name}
            </span>
            <span className="suggest-why">{reasonsLine(s.reasons)}</span>
            {added ? (
              <span className="suggest-added">Added</span>
            ) : (
              <button type="button" className="text-action" aria-label={`Add ${b.name}`} onClick={() => onAdd(b.botKey)}>
                Add
              </button>
            )}
          </li>
        );
      })}
    </ul>
  );
}

/** The reasons as one line of sentences: a reason that ends with its own period gets no second one. */
export function reasonsLine(reasons: readonly string[]): string {
  const parts = reasons.map((r) => r.trim().replace(/[.\s]+$/, "")).filter(Boolean);
  return parts.length > 0 ? `${parts.join(". ")}.` : "";
}
