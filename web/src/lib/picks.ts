// A choice with several picks or in steps (DECISIONS 097): the steps a card
// shows, your picks in each, and the one answer they make. The daemon builds
// what goes to the provider; this only says what you picked. Pure.
import { AskAction, type Ask, type AskOption } from "../gen/semper/v1/semper_pb";
import type { Choice } from "./answers";

export interface PickStep {
  /** The step's question; empty for a multi-select choice, whose question is the ask's. */
  prompt: string;
  options: AskOption[];
  multiSelect: boolean;
  allowCustom: boolean;
}

export interface PickForm {
  steps: PickStep[];
  /** A choice in steps, answered step by step; else a multi-select choice. */
  inSteps: boolean;
}

/** What you picked in one step. */
export interface StepPicks {
  /** Option values, in the order you picked them. */
  values: string[];
  /** A typed answer, where the step takes one. */
  text: string;
}

/** The steps of a choice answered with several picks, or undefined for a choice of one pick. */
export function pickForm(ask: Ask | undefined): PickForm | undefined {
  if (!ask) return undefined;
  if (ask.steps.length > 0) {
    return {
      inSteps: true,
      steps: ask.steps.map((s) => ({ prompt: s.prompt, options: s.options, multiSelect: s.multiSelect, allowCustom: s.allowCustom })),
    };
  }
  if (ask.multiSelect && ask.options.length > 0) {
    return { inSteps: false, steps: [{ prompt: "", options: ask.options, multiSelect: true, allowCustom: ask.allowCustom }] };
  }
  return undefined;
}

const NONE: StepPicks = { values: [], text: "" };

export function emptyPicks(form: PickForm): StepPicks[] {
  return form.steps.map(() => NONE);
}

function at(picks: readonly StepPicks[], i: number): StepPicks {
  return picks[i] ?? NONE;
}

function withStep(form: PickForm, picks: readonly StepPicks[], i: number, next: StepPicks): StepPicks[] {
  return form.steps.map((_, j) => (j === i ? next : at(picks, j)));
}

/** Pick or unpick an option: several in a multi-select step; one otherwise, which replaces a typed answer. */
export function togglePick(form: PickForm, picks: readonly StepPicks[], i: number, value: string): StepPicks[] {
  const step = form.steps[i];
  if (!step) return [...picks];
  const cur = at(picks, i);
  const on = cur.values.includes(value);
  if (step.multiSelect) return withStep(form, picks, i, { ...cur, values: on ? cur.values.filter((v) => v !== value) : [...cur.values, value] });
  return withStep(form, picks, i, { values: on ? [] : [value], text: "" });
}

/** Type in a step. In a step of one pick, typing replaces the pick. */
export function typePick(form: PickForm, picks: readonly StepPicks[], i: number, text: string): StepPicks[] {
  const step = form.steps[i];
  if (!step) return [...picks];
  const cur = at(picks, i);
  return withStep(form, picks, i, { values: step.multiSelect || text.trim() === "" ? cur.values : [], text });
}

/** A step's picks in its options' order, and its typed answer trimmed. */
function settled(step: PickStep, p: StepPicks): StepPicks {
  return { values: step.options.map((o) => o.value).filter((v) => p.values.includes(v)), text: step.allowCustom ? p.text.trim() : "" };
}

/** Your picks as one line: the options' labels, then what you typed. */
export function picksLabel(form: PickForm, picks: readonly StepPicks[]): string {
  return form.steps
    .flatMap((step, i) => {
      const s = settled(step, at(picks, i));
      return [...step.options.filter((o) => s.values.includes(o.value)).map((o) => o.label), ...(s.text ? [s.text] : [])];
    })
    .join(", ");
}

/** The answer your picks make, or undefined while nothing is picked. */
export function picksChoice(form: PickForm, picks: readonly StepPicks[]): Choice | undefined {
  const steps = form.steps.map((step, i) => settled(step, at(picks, i)));
  if (steps.every((s) => s.values.length === 0 && s.text === "")) return undefined;
  const label = picksLabel(form, picks);
  if (form.inSteps) return { action: AskAction.CHOOSE, values: [], steps, label };
  return { action: AskAction.CHOOSE, values: steps[0]!.values, text: steps[0]!.text, label };
}

/** The picks a choice you made holds, to show them while it waits out the Undo window. */
export function picksOf(form: PickForm, choice: Pick<Choice, "values" | "text" | "steps">): StepPicks[] {
  if (form.inSteps) return form.steps.map((_, i) => choice.steps?.[i] ?? NONE);
  return [{ values: choice.values, text: choice.text ?? "" }];
}
