// A thread's box (DECISIONS 211): "@agent" forwards the message to another
// agent instead, and slash commands act on this agent: /stop, /run <routine>,
// /note, /ask and /suggest (Suggest tasks, DECISIONS 260). The parsing is the launcher's (slashWord in lib/ask.ts,
// mentionAt in lib/launcher.ts), so there is one source of truth. What Enter
// will do is always said in the line under the box. Pure.
import { modeLine, slashWord } from "./ask";
import { matchRank } from "./fuzzy";

export type ThreadCommand = "stop" | "run" | "note" | "ask" | "suggest";

export const THREAD_COMMANDS: readonly ThreadCommand[] = ["stop", "run", "note", "ask", "suggest"];

/** A routine as the box needs it: whether Semper can run it now, and why not. */
export interface BoxRoutine {
  id: string;
  name: string;
  runnable: boolean;
  why: string;
}

/** What the box knows about this agent, to say what each command can do. */
export interface BoxFacts {
  name: string;
  /** Its provider's name: "Hermes". */
  provider: string;
  /** Semper can stop this agent's turn (its provider's Stop, DECISIONS 078, 102). */
  canStop: boolean;
  /** It works now. */
  working: boolean;
  /** It waits on you: an ask is docked or a run needs you. The Suggest tasks starter stays out of the way then. */
  needsYou?: boolean;
  routines: readonly BoxRoutine[];
  /** Why Suggest tasks cannot go now, in one line; "" when it can. */
  suggestWhy: string;
  /** What Suggest tasks costs (lib/suggest.ts suggestCost). */
  suggestCost: string;
}

export interface CommandState {
  enabled: boolean;
  /** Why it is off, in one line; "" when on. */
  why: string;
}

export type ThreadIntent =
  | { kind: "send"; text: string }
  | { kind: "forward"; text: string; to: readonly string[] }
  | { kind: "stop" }
  | { kind: "run"; query: string; routine: BoxRoutine | undefined }
  | { kind: "note"; text: string }
  | { kind: "ask"; text: string }
  | { kind: "suggest" };

/** The command word being typed at the start of the box ("/" or "/ru"): the menu's query. */
export function slashTyping(text: string): string | undefined {
  const m = /^\/([a-z]*)$/i.exec(text);
  return m ? m[1]!.toLowerCase() : undefined;
}

/** The routine /run names: by its words; with none named, the only one Semper can run. */
function routineFor(query: string, routines: readonly BoxRoutine[]): BoxRoutine | undefined {
  if (query === "") {
    const runnable = routines.filter((r) => r.runnable);
    return runnable.length === 1 ? runnable[0] : undefined;
  }
  // Words, not scattered letters: a near miss says so instead of running another routine.
  return routines
    .map((r, i) => ({ r, i, rank: matchRank(query, r.name) }))
    .filter((x): x is { r: BoxRoutine; i: number; rank: number } => x.rank !== undefined && x.rank <= 2)
    .sort((a, b) => a.rank - b.rank || a.i - b.i)[0]?.r;
}

/**
 * What Enter does with this text. A command acts on this agent, whatever
 * the @ picked; else agents picked with @ get the message instead; else it
 * goes to this agent. A slash word that is no command is just words.
 */
export function threadIntent(text: string, forwardTo: readonly string[], facts: BoxFacts): ThreadIntent {
  const cmd = slashWord(text, THREAD_COMMANDS);
  if (cmd) {
    switch (cmd.word) {
      case "stop":
        return { kind: "stop" };
      case "run":
        return { kind: "run", query: cmd.rest, routine: routineFor(cmd.rest, facts.routines) };
      case "note":
        return { kind: "note", text: cmd.rest };
      case "ask":
        return { kind: "ask", text: cmd.rest };
      case "suggest":
        return { kind: "suggest" };
    }
  }
  const t = text.trim();
  return forwardTo.length > 0 ? { kind: "forward", text: t, to: forwardTo } : { kind: "send", text: t };
}

/** What each command can do for this agent now, and why not in one line. */
export function commandStates(f: BoxFacts): Record<ThreadCommand, CommandState> {
  const on = { enabled: true, why: "" };
  const off = (why: string) => ({ enabled: false, why });
  const stop = !f.canStop ? off(`Semper cannot stop ${f.name}. Stop it in ${f.provider}.`) : !f.working ? off(`${f.name} is not working now, so there is nothing to stop.`) : on;
  const runnable = f.routines.filter((r) => r.runnable);
  const run =
    f.routines.length === 0
      ? off(`${f.name} has no routine Semper can see.`)
      : runnable.length === 0
        ? off(f.routines[0]!.why || `Semper cannot run ${f.name}'s routines. Run them in ${f.provider}.`)
        : on;
  return { stop, run, note: on, ask: on, suggest: f.suggestWhy ? off(f.suggestWhy) : on };
}

/** One row of the slash menu. */
export interface MenuCommand {
  command: ThreadCommand;
  /** "/stop", "/run Morning digest". */
  label: string;
  /** What it does, in a few words. */
  what: string;
  /** What picking it puts in the box. */
  insert: string;
  enabled: boolean;
  why: string;
}

const WHAT: Record<ThreadCommand, (name: string) => string> = {
  stop: (name) => `Stop what ${name} is doing`,
  run: () => "Run it now",
  note: (name) => `Pin a note for ${name}`,
  ask: (name) => `Ask Semper about ${name}`,
  suggest: (name) => `Ask ${name} to suggest tasks`,
};

/** The menu while "/" and a few letters are typed: the commands that match, each routine as its own /run. */
export function menuCommands(query: string, f: BoxFacts): MenuCommand[] {
  const states = commandStates(f);
  const out: MenuCommand[] = [];
  for (const c of THREAD_COMMANDS) {
    if (!c.startsWith(query)) continue;
    const s = states[c];
    if (c === "run" && f.routines.length > 0) {
      for (const r of f.routines) {
        out.push({ command: c, label: `/run ${r.name}`, what: WHAT.run(f.name), insert: `/run ${r.name}`, enabled: r.runnable, why: r.runnable ? "" : r.why || s.why });
      }
      continue;
    }
    out.push({ command: c, label: `/${c}`, what: WHAT[c](f.name), insert: c === "stop" || c === "suggest" ? `/${c}` : `/${c} `, enabled: s.enabled, why: s.why });
  }
  return out;
}

/**
 * The line under the box: what Enter will do, or why it will do nothing.
 * Empty for a message to this agent: the box's own line says that.
 */
export function threadLine(intent: ThreadIntent, f: BoxFacts, holdMs: number, forwardTo: readonly { name: string; provider: string }[] = []): string {
  const states = commandStates(f);
  const when = holdMs > 0 ? `in ${Math.round(holdMs / 1000)} s` : "now";
  switch (intent.kind) {
    case "send":
      return "";
    case "forward":
      return `${modeLine("send", forwardTo, holdMs)} Not to ${f.name}.`;
    case "stop":
      return states.stop.enabled ? `Enter stops ${f.name} ${when}. Undo takes it back.` : states.stop.why;
    case "run": {
      if (f.routines.length === 0) return states.run.why;
      const r = intent.routine;
      if (!r) {
        if (intent.query !== "") return `No routine of ${f.name} is called "${intent.query}".`;
        const first = f.routines.find((x) => x.runnable) ?? f.routines[0]!;
        return `Name the routine to run: /run ${first.name}.`;
      }
      if (!r.runnable) return r.why || states.run.why;
      return holdMs > 0 ? `Enter runs ${r.name} ${when}. Undo takes it back.` : `Enter runs ${r.name} now.`;
    }
    case "note":
      if (intent.text === "") return `Type the note, then press Enter to pin it for ${f.name}.`;
      return `Pins a note for ${f.name}${holdMs > 0 ? ` ${when}` : ""}. Nothing is sent now. ${f.name} gets it with your next message.`;
    case "ask":
      if (intent.text === "") return `Type a question about ${f.name}, then press Enter.`;
      return `Asks Semper about ${f.name}. No agent is woken.`;
    case "suggest":
      if (!states.suggest.enabled) return states.suggest.why;
      return holdMs > 0 ? `${f.suggestCost} Enter sends it ${when}. Undo takes it back.` : `${f.suggestCost} Enter sends it now.`;
  }
}
