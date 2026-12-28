// The agent picker's list, as New chat draws it (DESIGN 7.8): each agent's
// light, its look, its name and what it is doing, those that cannot get a
// message last with why. The launcher, a thread's "@" and "Send to…" share it
// (DECISIONS 210, 211), so a pick looks and reads the same everywhere.
import type { ReactNode } from "react";
import type { LaunchTarget } from "../lib/launcher";
import { AgentMark } from "./AgentMark";
import { LightShape } from "./Light";

/** An agent's light and look, before its name. */
export function TargetMark({ t }: { t: LaunchTarget }) {
  return (
    <>
      <span className="light-slot">
        <LightShape state={t.light} />
      </span>
      <AgentMark bot={t.bot} />
    </>
  );
}

interface Props {
  /** The list's id; each option is `${id}-${index}`, for aria-activedescendant. */
  id: string;
  options: readonly LaunchTarget[];
  /** The active option, -1 for none. */
  current: number;
  onActive: (index: number) => void;
  onPick: (t: LaunchTarget) => void;
  /** What shows in place of the list when it is empty or full. */
  empty?: ReactNode;
  label?: string;
}

export function AgentOptions({ id, options, current, onActive, onPick, empty, label = "Agents" }: Props) {
  return (
    <ul className="picker-list" id={id} role="listbox" aria-label={label}>
      {empty !== undefined ? (
        <li className="picker-empty">{empty}</li>
      ) : (
        options.map((t, i) => (
          <li
            key={t.bot.botKey}
            id={`${id}-${i}`}
            role="option"
            aria-selected={i === current}
            aria-disabled={t.pickable ? undefined : true}
            className="picker-option"
            onMouseMove={() => t.pickable && onActive(i)}
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => onPick(t)}
          >
            <TargetMark t={t} />
            <span className="picker-name">{t.bot.name}</span>
            <span className="picker-note">{t.pickable ? t.note : t.why}</span>
          </li>
        ))
      )}
    </ul>
  );
}
