// Suggested tasks on the demo source (DECISIONS 260), answered like the daemon
// (internal/api/suggestions.go, internal/engine/suggestions.go): the same
// checks and sentences. A Suggest tasks send opens an ask; the made-up agent's
// reply brings its scripted tasks, read from the reply; Start is a send that
// starts its suggestion; Dismiss records nothing but the dismiss.
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  DismissSuggestionRequestSchema,
  DismissSuggestionResponseSchema,
  SuggestAskSchema,
  SuggestAskState,
  SuggestionSchema,
  SuggestionSource,
  SuggestionState,
  type SendPromptRequest,
  type SuggestAsk,
  type Suggestion,
  type WatchEventsResponse,
} from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { suggestPrompt } from "../lib/suggest";

/** A task as an agent suggests it. */
export interface DemoTask {
  title: string;
  why: string;
  /** The other agent it is for (DECISIONS 307). */
  for?: string;
}

/** What each made-up agent suggests when asked, by its short name. muninn answers in its own words. */
export const SUGGEST_REPLIES: Record<string, readonly DemoTask[]> = {
  blog: [
    { title: "Get the launch post reviewed", why: "The draft in pull request 142 needs one review before Thursday." },
    { title: "Write the v2 changelog", why: "The launch post links to it, and it is still empty." },
    { title: "Refresh the docs screenshots", why: "Three pages still show the old sidebar." },
  ],
  research: [
    { title: "Compare the three tracing tools", why: "You asked about Tempo last week. A short table would settle it." },
    { title: "Track the worker memory incidents", why: "Both incidents this week came from memory limits." },
  ],
  triage: [
    { title: "Tune the worker pool memory alert", why: "It paged twice this week for the same cause." },
    { title: "Close the stale alerts", why: "Eleven alerts have not fired in 90 days." },
  ],
  social: [
    { title: "Draft the launch thread", why: "It can go out right after blog's post." },
    { title: "Answer the open replies", why: "Four replies from yesterday wait for an answer." },
  ],
  muninn: [],
  inbox: [
    { title: "Draft the renewal reminders", why: "Three contracts renew this month." },
    { title: "Unsubscribe from the vendor newsletters", why: "They are a third of the inbox." },
  ],
};

/** What a scripted answer says: the lines Semper reads, or the agent's own words. */
export function suggestReplyText(tasks: readonly DemoTask[]): string {
  if (tasks.length === 0) return "I could tidy the old labels, or start a template for bug reports. Tell me which.";
  return `Here is what I could take on next.\n\n${tasks.map((t) => `Suggested: ${t.title} - ${t.why}`).join("\n")}`;
}

interface Options {
  emit: (type: string, entity: WatchEventsResponse["entity"]) => void;
  clock: () => Date;
  /** Suggestions there when the demo starts: scout's, through the tool (plain Vite). */
  start?: { botKey: string; tasks: readonly DemoTask[]; at: Date };
}

function refused(msg: string, code: Code): ConnectError {
  return new ConnectError(msg, code);
}

const key = (title: string) => title.toLowerCase().split(/\s+/).filter(Boolean).join(" ").replace(/\.$/, "");

export function suggestionsDemo(o: Options) {
  let list: Suggestion[] = [];
  const asks = new Map<string, SuggestAsk>();
  // Which send started a suggestion, so its run is known once it lands.
  const sentBy = new Map<string, string>();
  let n = 0;

  const add = (botKey: string, tasks: readonly DemoTask[], source: SuggestionSource, entryId: string, runId: string, at: Date): number => {
    let found = 0;
    tasks.slice(0, 5).forEach((t, i) => {
      const same = list.find((s) => s.botKey === botKey && s.state === SuggestionState.OPEN && key(s.title) === key(t.title) && s.forAgent === (t.for ?? ""));
      const s = create(SuggestionSchema, {
        id: same?.id ?? `sug_demo_${++n}_${i}`,
        botKey,
        title: t.title,
        why: t.why,
        forAgent: t.for ?? "",
        source,
        state: SuggestionState.OPEN,
        at: timestampFromDate(at),
        runId,
        entryId,
      });
      list = same ? list.map((x) => (x.id === same.id ? s : x)) : [...list, s];
      o.emit("suggestion.recorded", { case: "suggestion", value: s });
      found += 1;
    });
    return found;
  };
  if (o.start) add(o.start.botKey, o.start.tasks, SuggestionSource.TOOL, "sug_demo_scout", "", o.start.at);

  const setAsk = (a: SuggestAsk) => {
    asks.set(a.nonce, a);
    o.emit("suggest_ask.updated", { case: "suggestAsk", value: a });
  };

  const methods: Pick<SemperData, "dismissSuggestion"> = {
    async dismissSuggestion(req) {
      const r = create(DismissSuggestionRequestSchema, req);
      if (!r.suggestionId) throw refused("Say which suggestion to dismiss.", Code.InvalidArgument);
      const s = list.find((x) => x.id === r.suggestionId);
      if (!s) throw refused("There is no such suggestion.", Code.NotFound);
      if (s.state === SuggestionState.STARTED) throw refused("This suggestion was started already.", Code.FailedPrecondition);
      if (s.state !== SuggestionState.OPEN) throw refused("This suggestion was dismissed already.", Code.FailedPrecondition);
      const out = create(SuggestionSchema, { ...s, state: SuggestionState.DISMISSED });
      list = list.map((x) => (x.id === s.id ? out : x));
      o.emit("suggestion.dismissed", { case: "suggestion", value: out });
      return create(DismissSuggestionResponseSchema, { suggestion: out });
    },
  };

  return {
    methods,
    /** What the snapshot shows: open ones and those started. */
    all: (): Suggestion[] => list.filter((s) => s.state !== SuggestionState.DISMISSED),
    /** Each agent's newest ask. */
    asks: (): SuggestAsk[] => {
      const newest = new Map<string, SuggestAsk>();
      for (const a of asks.values()) newest.set(a.botKey, a);
      return [...newest.values()];
    },
    /** The daemon's checks on a send's suggestion parts. */
    checkSend(r: SendPromptRequest) {
      if (r.suggest && r.suggestionId) throw refused("A message asks for suggestions or starts one, not both.", Code.InvalidArgument);
      if (r.suggest && !r.text.includes(suggestPrompt(r.botKey.split(":")[0] ?? ""))) {
        throw refused("This message does not ask for suggestions the way this agent answers. Use Suggest tasks.", Code.InvalidArgument);
      }
      if (!r.suggestionId) return;
      const s = list.find((x) => x.id === r.suggestionId);
      if (!s) throw refused("There is no such suggestion.", Code.NotFound);
      if (!s.forAgent && s.botKey !== r.botKey) throw refused("This suggestion is another agent's. Start it from its own agent.", Code.InvalidArgument);
      if (s.state === SuggestionState.STARTED) throw refused("This suggestion was started already.", Code.FailedPrecondition);
      if (s.state !== SuggestionState.OPEN) throw refused("This suggestion was dismissed.", Code.FailedPrecondition);
    },
    /** A send was queued: Suggest tasks opens an ask, Start starts its suggestion. */
    sent(r: SendPromptRequest, nonce: string) {
      const at = timestampFromDate(o.clock());
      if (r.suggest) setAsk(create(SuggestAskSchema, { nonce, botKey: r.botKey, state: SuggestAskState.ASKED, at }));
      const s = r.suggestionId ? list.find((x) => x.id === r.suggestionId) : undefined;
      if (s) {
        sentBy.set(s.id, nonce);
        const out = create(SuggestionSchema, { ...s, state: SuggestionState.STARTED, startedAt: at });
        list = list.map((x) => (x.id === s.id ? out : x));
        o.emit("suggestion.started", { case: "suggestion", value: out });
      }
    },
    /** True for a Suggest tasks send. */
    isAsk: (nonce: string): boolean => asks.has(nonce),
    /** The send landed in a run: its ask and its suggestion know it. */
    landed(nonce: string, runId: string) {
      const a = asks.get(nonce);
      if (a && !a.runId) setAsk(create(SuggestAskSchema, { ...a, runId }));
      const s = list.find((x) => x.state === SuggestionState.STARTED && !x.startRunId && sentBy.get(x.id) === nonce);
      if (s) {
        const out = create(SuggestionSchema, { ...s, startRunId: runId });
        list = list.map((x) => (x.id === s.id ? out : x));
        o.emit("suggestion.updated", { case: "suggestion", value: out });
      }
    },
    /** The agent answered a Suggest tasks: its lines become suggestions, or it answered in its own words. */
    answered(nonce: string, tasks: readonly DemoTask[], entryId: string, runId: string) {
      const a = asks.get(nonce);
      if (!a) return;
      const found = add(a.botKey, tasks, SuggestionSource.REPLY, entryId, runId, o.clock());
      setAsk(create(SuggestAskSchema, { ...a, state: found > 0 ? SuggestAskState.READ : SuggestAskState.OWN_WORDS, found }));
    },
  };
}
