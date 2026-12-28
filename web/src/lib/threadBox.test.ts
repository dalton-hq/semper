import { describe, expect, it } from "vitest";
import { boxMode, slashWord } from "./ask";
import { commandStates, menuCommands, slashTyping, threadIntent, threadLine, type BoxFacts } from "./threadBox";

const facts: BoxFacts = {
  name: "research",
  provider: "Grok Bot",
  canStop: true,
  working: true,
  routines: [
    { id: "r1", name: "Morning digest", runnable: true, why: "" },
    { id: "r2", name: "Weekly cleanup", runnable: false, why: "It is paused in Hermes." },
  ],
  suggestWhy: "",
  suggestCost: "Asks research for ideas. Starts one run.",
};

describe("slashWord", () => {
  it("is the launcher's and the thread's one parser", () => {
    expect(slashWord("/note  freeze deploys ", ["ask", "send", "note"])).toEqual({ word: "note", rest: "freeze deploys" });
    expect(slashWord("/NOTE x", ["note"])).toEqual({ word: "note", rest: "x" });
    expect(slashWord("/notes x", ["note"])).toBeUndefined();
    expect(slashWord("hi /note x", ["note"])).toBeUndefined();
    // The launcher keeps its modes.
    expect(boxMode("/note freeze", 1)).toEqual({ mode: "note", text: "freeze" });
  });
});

describe("slashTyping", () => {
  it("is the command word being typed at the start, for the menu", () => {
    expect(slashTyping("/")).toBe("");
    expect(slashTyping("/ru")).toBe("ru");
    expect(slashTyping("/run ")).toBeUndefined();
    expect(slashTyping("a /")).toBeUndefined();
    expect(slashTyping("")).toBeUndefined();
  });
});

describe("threadIntent", () => {
  it("sends to this agent unless a command or an @ says otherwise", () => {
    expect(threadIntent("Check the build", [], facts)).toEqual({ kind: "send", text: "Check the build" });
    expect(threadIntent("/unknown thing", [], facts)).toEqual({ kind: "send", text: "/unknown thing" });
  });

  it("forwards to the agents picked with @", () => {
    expect(threadIntent("Check the build", ["hermes:triage"], facts)).toEqual({ kind: "forward", text: "Check the build", to: ["hermes:triage"] });
  });

  it("reads each command and what follows it", () => {
    expect(threadIntent("/stop", [], facts)).toEqual({ kind: "stop" });
    expect(threadIntent("/note Freeze deploys", [], facts)).toEqual({ kind: "note", text: "Freeze deploys" });
    expect(threadIntent("/ask is it stuck?", [], facts)).toEqual({ kind: "ask", text: "is it stuck?" });
    expect(threadIntent("/suggest", [], facts)).toEqual({ kind: "suggest" });
    // A command wins over @: it acts on this agent.
    expect(threadIntent("/stop", ["hermes:triage"], facts)).toEqual({ kind: "stop" });
  });

  it("finds the routine /run names, by its words", () => {
    expect(threadIntent("/run morning", [], facts)).toEqual({ kind: "run", query: "morning", routine: facts.routines[0] });
    expect(threadIntent("/run weekly", [], facts)).toEqual({ kind: "run", query: "weekly", routine: facts.routines[1] });
    expect(threadIntent("/run nothing like it", [], facts)).toEqual({ kind: "run", query: "nothing like it", routine: undefined });
    // With one routine that can run, /run alone means it.
    expect(threadIntent("/run", [], facts)).toEqual({ kind: "run", query: "", routine: facts.routines[0] });
  });
});

describe("commandStates", () => {
  it("offers what Semper can do for this agent now", () => {
    const s = commandStates(facts);
    expect(s.stop).toEqual({ enabled: true, why: "" });
    expect(s.run).toEqual({ enabled: true, why: "" });
    expect(s.note.enabled).toBe(true);
    expect(s.ask.enabled).toBe(true);
  });

  it("says in one line why a command is off", () => {
    expect(commandStates({ ...facts, working: false }).stop).toEqual({ enabled: false, why: "research is not working now, so there is nothing to stop." });
    expect(commandStates({ ...facts, canStop: false }).stop).toEqual({ enabled: false, why: "Semper cannot stop research. Stop it in Grok Bot." });
    expect(commandStates({ ...facts, routines: [] }).run).toEqual({ enabled: false, why: "research has no routine Semper can see." });
    expect(commandStates({ ...facts, routines: [facts.routines[1]!] }).run).toEqual({ enabled: false, why: "It is paused in Hermes." });
  });
});

describe("menuCommands", () => {
  it("lists the commands that match what is typed, each routine as its own /run", () => {
    expect(menuCommands("", facts).map((c) => c.label)).toEqual(["/stop", "/run Morning digest", "/run Weekly cleanup", "/note", "/ask", "/suggest"]);
    expect(menuCommands("su", facts)).toEqual([
      { command: "suggest", label: "/suggest", what: "Ask research to suggest tasks", insert: "/suggest", enabled: true, why: "" },
    ]);
    expect(menuCommands("r", facts).map((c) => c.label)).toEqual(["/run Morning digest", "/run Weekly cleanup"]);
    expect(menuCommands("zz", facts)).toEqual([]);
    const weekly = menuCommands("run", facts)[1]!;
    expect(weekly).toMatchObject({ enabled: false, why: "It is paused in Hermes.", insert: "/run Weekly cleanup" });
  });

  it("shows /suggest off with why when the agent cannot get the message", () => {
    const [s] = menuCommands("suggest", { ...facts, suggestWhy: "Semper stopped sending to Hermes." });
    expect(s).toMatchObject({ enabled: false, why: "Semper stopped sending to Hermes." });
  });

  it("shows /run off with its reason when there is no routine", () => {
    const [run] = menuCommands("run", { ...facts, routines: [] });
    expect(run).toMatchObject({ label: "/run", enabled: false, why: "research has no routine Semper can see." });
  });
});

describe("threadLine", () => {
  const agents = [{ name: "triage", provider: "Hermes" }];
  it("always says what Enter does", () => {
    expect(threadLine({ kind: "forward", text: "x", to: ["k"] }, facts, 4000, agents)).toBe("Sends to triage in Hermes in 4 s. 1 run. Not to research.");
    expect(threadLine({ kind: "stop" }, facts, 4000)).toBe("Enter stops research in 4 s. Undo takes it back.");
    expect(threadLine({ kind: "stop" }, { ...facts, working: false }, 4000)).toBe("research is not working now, so there is nothing to stop.");
    expect(threadLine({ kind: "run", query: "morning", routine: facts.routines[0] }, facts, 0)).toBe("Enter runs Morning digest now.");
    expect(threadLine({ kind: "run", query: "weekly", routine: facts.routines[1] }, facts, 0)).toBe("It is paused in Hermes.");
    expect(threadLine({ kind: "run", query: "zz", routine: undefined }, facts, 0)).toBe('No routine of research is called "zz".');
    expect(threadLine({ kind: "run", query: "", routine: undefined }, { ...facts, routines: [...facts.routines, { id: "r3", name: "Recap", runnable: true, why: "" }] }, 0)).toBe(
      "Name the routine to run: /run Morning digest.",
    );
    expect(threadLine({ kind: "note", text: "Freeze" }, facts, 4000)).toBe("Pins a note for research in 4 s. Nothing is sent now. research gets it with your next message.");
    expect(threadLine({ kind: "note", text: "" }, facts, 4000)).toBe("Type the note, then press Enter to pin it for research.");
    expect(threadLine({ kind: "ask", text: "stuck?" }, facts, 4000)).toBe("Asks Semper about research. No agent is woken.");
    expect(threadLine({ kind: "ask", text: "" }, facts, 4000)).toBe("Type a question about research, then press Enter.");
    expect(threadLine({ kind: "send", text: "x" }, facts, 4000)).toBe("");
    expect(threadLine({ kind: "suggest" }, facts, 4000)).toBe("Asks research for ideas. Starts one run. Enter sends it in 4 s. Undo takes it back.");
    expect(threadLine({ kind: "suggest" }, facts, 0)).toBe("Asks research for ideas. Starts one run. Enter sends it now.");
    expect(threadLine({ kind: "suggest" }, { ...facts, suggestWhy: "Semper stopped sending to Hermes." }, 4000)).toBe("Semper stopped sending to Hermes.");
  });
});
