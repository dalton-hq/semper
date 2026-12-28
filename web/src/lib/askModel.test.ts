import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { AskSemperStreamResponseSchema, ModelAnswerSchema } from "../gen/semper/v1/semper_pb";
import { askModelLine, botSendsLine, botsGoOn, idleAsk, localHost, modelAskReducer, onThisComputer, sendsLine, type ModelAsk } from "./askModel";

describe("the setup sheet's words", () => {
  it("says what leaves this computer, and to which host", () => {
    expect(sendsLine("anthropic", "")).toBe("Your question and the messages and reports Semper finds for it, sent to api.anthropic.com.");
    expect(sendsLine("local", "http://127.0.0.1:1234/v1/")).toBe(
      "Nothing leaves this computer: your question and what Semper finds for it go to the model server at 127.0.0.1:1234/v1.",
    );
    expect(localHost("http://localhost:11434/v1")).toBe("localhost:11434/v1");
    // The Codex on this computer asks OpenAI (DECISIONS 395): the daemon's words (askmodel.Setup.Sends).
    expect(sendsLine("codex", "")).toBe(
      "Your question and the messages and reports Semper finds for it, sent to OpenAI by the Codex on this computer. It uses the account Codex is signed in with.",
    );
    expect(botSendsLine("codex", "")).toBe(
      "Each bot's job, its notes, its chats with the files you attach, and what its tools return, sent to OpenAI by the Codex on this computer while it works.",
    );
  });

  it("says where bots' chats go on, and that their files do not go along", () => {
    const rest = (company: string, before: string) => `what was said in them goes to ${company}, also what a bot wrote about your files. Files you sent to ${before} do not.`;
    expect(botsGoOn("local", "codex")).toBe(`Your bots' chats go on with Codex: ${rest("OpenAI", "a model here")}`);
    expect(botsGoOn("anthropic", "codex")).toBe(`Your bots' chats go on with Codex: ${rest("OpenAI", "Claude")}`);
    expect(botsGoOn("codex", "anthropic")).toBe(`Your bots' chats go on with Claude: ${rest("Anthropic", "Codex")}`);
    for (const [from, to] of [["", "codex"], ["codex", "codex"], ["codex", "local"], ["anthropic", "local"]] as const) expect(botsGoOn(from, to)).toBe("");
  });

  it("says under the box who answers and where the question goes", () => {
    expect(askModelLine({ where: "anthropic", modelName: "Claude Sonnet 5.5", host: "api.anthropic.com" })).toBe(
      "Claude Sonnet 5.5 answers from what Semper has seen, through api.anthropic.com. No agent is woken.",
    );
    expect(askModelLine({ where: "local", modelName: "llama3.1 on this computer", host: "127.0.0.1:11434/v1" })).toBe(
      "llama3.1 on this computer answers from what Semper has seen. No agent is woken.",
    );
    expect(askModelLine({ where: "codex", modelName: "Codex (made-up-1)", host: "OpenAI" })).toBe("Codex (made-up-1) answers from what Semper has seen, through OpenAI. No agent is woken.");
  });

  it("takes only an address on this computer for a local model", () => {
    for (const ok of ["http://127.0.0.1:11434/v1", "http://localhost:1234/v1", "https://[::1]:8080", "http://127.0.0.1"]) expect(onThisComputer(ok)).toBe(true);
    for (const no of ["http://192.168.1.5:11434/v1", "https://api.openai.com/v1", "ftp://127.0.0.1", "http://127.0.0.1.evil.test/v1", ""]) {
      expect(onThisComputer(no)).toBe(false);
    }
  });
});

describe("one question as its stream comes in", () => {
  const ev = (init: Parameters<typeof create<typeof AskSemperStreamResponseSchema>>[1]) => ({
    type: "event" as const,
    event: create(AskSemperStreamResponseSchema, init),
  });

  it("shows what the model reads, the answer as it is written, then the answer", () => {
    let s: ModelAsk = modelAskReducer(idleAsk, { type: "start", question: "are we launching?" });
    expect(s).toMatchObject({ phase: "asking", progress: "Reading what Semper has…" });
    s = modelAskReducer(s, ev({ event: { case: "progress", value: "Searching messages and reports for \"launch\"…" } }));
    expect(s.progress).toBe("Searching messages and reports for \"launch\"…");
    s = modelAskReducer(s, ev({ event: { case: "draft", value: { text: "Let me look." } } }));
    expect(s).toMatchObject({ draft: "Let me look.", progress: "" });
    s = modelAskReducer(s, ev({ event: { case: "draft", value: { restart: true, text: "" } } }));
    s = modelAskReducer(s, ev({ event: { case: "draft", value: { text: "Yes. blog " } } }));
    s = modelAskReducer(s, ev({ event: { case: "draft", value: { text: "drafted it." } } }));
    expect(s.draft).toBe("Yes. blog drafted it.");
    const answer = create(ModelAnswerSchema, { text: "Yes. blog drafted it.", byline: "Answered by Claude Sonnet 5.5 from what Semper has read. About 3,200 tokens." });
    s = modelAskReducer(s, ev({ event: { case: "answer", value: answer } }));
    expect(s).toMatchObject({ phase: "done", draft: "", progress: "", answer });
    // A late event from an earlier question changes nothing.
    expect(modelAskReducer(s, ev({ event: { case: "progress", value: "late" } }))).toBe(s);
    expect(modelAskReducer(s, { type: "failed", error: "x" })).toBe(s);
  });

  it("says when the stream broke", () => {
    const s = modelAskReducer(modelAskReducer(idleAsk, { type: "start", question: "q" }), { type: "failed", error: "Semper is not running." });
    expect(s).toMatchObject({ phase: "failed", error: "Semper is not running." });
    expect(modelAskReducer(s, { type: "reset" })).toBe(idleAsk);
  });
});
