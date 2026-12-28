import type { CSSProperties } from "react";
import { LIGHT_SHAPES, LIGHT_WORDS, type LightState } from "../lib/lights";

interface ShapeProps {
  state: LightState;
  style?: CSSProperties;
}

/** The light alone, hidden from screen readers. Use it only next to words that say the state. */
export function LightShape({ state, style }: ShapeProps) {
  return <span className="light-shape" data-state={state} data-shape={LIGHT_SHAPES[state]} aria-hidden="true" style={style} />;
}

interface LightProps {
  state: LightState;
  /** Words next to the light. Defaults to the state's words. */
  label?: string;
  /** Keep the words for screen readers only, when the row already shows them another way. */
  hideLabel?: boolean;
}

/** A state drawn as a light (DESIGN 8.2), with its words. */
export function Light({ state, label, hideLabel = false }: LightProps) {
  return (
    <span className="light" data-state={state}>
      <LightShape state={state} />
      <span className={hideLabel ? "sr-only" : "light-words"}>{label ?? LIGHT_WORDS[state]}</span>
    </span>
  );
}
