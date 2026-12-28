import { useId, useState, type KeyboardEvent, type ReactNode } from "react";
import { ConnectError } from "@connectrpc/connect";
import { InstalledAgentState, type AskModel, type InstalledAgent } from "../gen/semper/v1/semper_pb";
import {
  botSendsLine,
  botsGoOn,
  CLAUDE_MODELS,
  codexFirst,
  codexLabel,
  codexNote,
  DEFAULT_LOCAL_URL,
  localChoices,
  localFound,
  localRoom,
  onThisComputer,
  sendsLine,
  WEB_NEEDS_CLAUDE,
  type LocalChoice,
  type Where,
} from "../lib/askModel";
import { useInstalledCodex, useLocalModels, useSemperBots, useSetAskModel } from "../lib/data";

/**
 * Where Ask Semper's model runs (DECISIONS 159, DESIGN 7.2): the Codex that is
 * signed in on this computer, which Semper finds by itself (DECISIONS 395), the
 * person's own Anthropic API key, or a model server on this computer, whose
 * models Semper lists so that nobody types a name (DECISIONS 363). Off until
 * they choose: a Codex that is here is picked for them, not turned on. Before
 * anything is kept, the sheet says exactly what leaves this computer with each
 * question and to which host. The key is write only: it goes to the daemon
 * once, then to the keychain, and is never shown again. Another model, or
 * none, removes it, and the sheet says so first.
 */
interface Props {
  model: AskModel;
  /** Kept: the model as it is now. */
  onDone?: (m: AskModel) => void;
  onCancel?: () => void;
  /** Settings shows Turn off when a model is on. */
  canTurnOff?: boolean;
  /** Set up from New bot (DECISIONS 340): the same setup, in words about bots. */
  forBots?: boolean;
}

function reason(e: unknown): string {
  if (e instanceof ConnectError) return e.rawMessage;
  if (e instanceof Error) return e.message;
  return "";
}

export function AskModelSetup({ model, onDone, onCancel, canTurnOff = false, forBots = false }: Props) {
  const set = useSetAskModel();
  const bots = useSemperBots();
  const on = model.where !== "";
  const codex = useInstalledCodex();
  const here = codex.data ?? undefined;
  const codexReady = here?.state === InstalledAgentState.READY;
  // What is on stays picked. With nothing on, the Codex that is ready here is, until the person picks.
  const [chosen, setWhere] = useState<Where>();
  const where = chosen ?? ((model.where || (codexReady ? "codex" : "anthropic")) as Where);
  const [codexModel, setCodexModel] = useState(model.where === "codex" ? model.model : "");
  const [claude, setClaude] = useState(model.where === "anthropic" && model.model ? model.model : CLAUDE_MODELS[0].model);
  const [key, setKey] = useState("");
  const [url, setUrl] = useState(model.where === "local" && model.baseUrl ? model.baseUrl : DEFAULT_LOCAL_URL);
  const [local, setLocal] = useState(model.where === "local" ? model.model : "");
  // The models on this computer: picked from the list, or named by hand for a server Semper did not find.
  const found = useLocalModels();
  const servers = found.data ?? [];
  const choices = localChoices(servers);
  const usable = choices.filter((c) => !c.model.noTools);
  const [picked, setPicked] = useState<string>();
  const [byHand, setByHand] = useState<boolean>();
  const now = model.where === "local" ? choices.find((c) => c.server.baseUrl === model.baseUrl && c.model.name === model.model) : undefined;
  const hand = byHand ?? (choices.length === 0 || (model.where === "local" && !now));
  const choice = usable.find((c) => c.key === picked) ?? now ?? (usable.length === 1 ? usable[0] : undefined);
  const localUrl = hand ? url : (choice?.server.baseUrl ?? servers[0]?.baseUrl ?? DEFAULT_LOCAL_URL);
  const ids = { key: useId(), url: useId(), local: useId(), where: useId(), claude: useId(), codex: useId() };
  const keySet = model.where === "anthropic" && model.keySet;
  const urlOk = onThisComputer(url);
  const ready =
    where === "codex" ? codexReady : where === "anthropic" ? key.trim() !== "" || keySet : hand ? urlOk && local.trim() !== "" : choice !== undefined && !choice.model.noTools;

  const submit = () => {
    if (!ready || set.isPending) return;
    const req =
      where === "codex"
        ? { where, model: codexModel }
        : where === "anthropic"
          ? { where, model: claude, apiKey: key.trim() }
          : hand || !choice
            ? { where, model: local.trim(), baseUrl: url.trim() }
            : { where, model: choice.model.name, baseUrl: choice.server.baseUrl };
    set.mutate(req, {
      onSuccess: (m) => {
        setKey("");
        if (m) onDone?.(m);
      },
    });
  };
  const turnOff = () => set.mutate({ where: "" }, { onSuccess: (m) => m && onDone?.(m) });
  // The sheet can sit inside the box's own form: Enter here turns the model on, never asks.
  const onKey = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key !== "Enter") return;
    e.preventDefault();
    e.stopPropagation();
    submit();
  };

  const first = codexFirst(here, model.where);
  // Picked and not ready: the line stands next to Look again instead.
  const note = codexReady || where !== "codex" ? codexNote(here) : "";
  // Without an answer about Codex there is nothing to say, unless it is what is on.
  const codexChoice =
    here || model.where === "codex" ? (
      <label>
        <input type="radio" name={ids.where} checked={where === "codex"} onChange={() => setWhere("codex")} />
        <span>
          {codexLabel(here)}
          {note ? <span className="ask-model-found">{note}</span> : null}
        </span>
      </label>
    ) : null;
  const moves = (bots.data?.bots.length ?? 0) > 0 ? botsGoOn(model.where, where) : "";
  const webEnds = model.where === "anthropic" && where !== "anthropic" && (bots.data?.bots.some((b) => b.web && !b.archived) ?? false);

  return (
    <div className="ask-model-setup" role="group" aria-label={forBots ? "Set up a model for your bots" : "Set up a model for Ask Semper"}>
      <p className="ask-model-lead">
        {forBots
          ? "Your bots think with a model you bring. You set it up once, for every bot. Ask Semper then answers in words with it too."
          : "A model reads what Semper has and answers in a few sentences, with the runs and messages it used. It can only read: it never sends a message, answers an ask or changes anything."}
      </p>
      <fieldset className="ask-model-choice">
        <legend id={ids.where}>Where the model runs</legend>
        {first ? codexChoice : null}
        <label>
          <input type="radio" name={ids.where} checked={where === "anthropic"} onChange={() => setWhere("anthropic")} />
          Claude, with your Anthropic API key
        </label>
        <label>
          <input type="radio" name={ids.where} checked={where === "local"} onChange={() => setWhere("local")} />
          <span>
            A model on this computer, through Ollama or LM Studio
            {localFound(servers) ? <span className="ask-model-found">{localFound(servers)}</span> : null}
          </span>
        </label>
        {first ? null : codexChoice}
      </fieldset>

      {where === "codex" ? (
        <CodexPick
          id={ids.codex}
          codex={here}
          model={codexModel}
          now={model.where === "codex" ? model.model : ""}
          forBots={forBots}
          onPick={setCodexModel}
          onLook={() => void codex.refetch()}
          looking={codex.isFetching}
        />
      ) : where === "anthropic" ? (
        <>
          <label className="conn-field" htmlFor={ids.key}>
            Anthropic API key
          </label>
          <input
            id={ids.key}
            className="conn-input"
            type="password"
            autoComplete="off"
            spellCheck={false}
            placeholder={keySet ? "Set. Paste a new key to change it" : "sk-ant-..."}
            value={key}
            onChange={(e) => {
              setWhere("anthropic"); // a Codex found just now does not take the place of a key half typed
              setKey(e.target.value);
            }}
            onKeyDown={onKey}
          />
          <p className="conn-meta">
            From the Claude Console, Settings, API keys. Semper keeps it in your keychain and never shows it again.
            {keySet ? " Turning Claude off removes it." : ""}
          </p>
          {/* Each bot picks its own model: this one is Ask Semper's. */}
          {forBots ? null : (
            <fieldset className="ask-model-choice">
              <legend id={ids.claude}>Model</legend>
              {CLAUDE_MODELS.map((m) => (
                <label key={m.model}>
                  <input type="radio" name={ids.claude} checked={claude === m.model} onChange={() => setClaude(m.model)} />
                  {m.label}. <span className="ask-model-note">{m.note}</span>
                </label>
              ))}
            </fieldset>
          )}
        </>
      ) : found.isPending ? (
        <p className="conn-meta">Looking for Ollama and LM Studio.</p>
      ) : !hand ? (
        <LocalPick
          id={ids.local}
          choices={choices}
          choice={choice}
          forBots={forBots}
          onPick={setPicked}
          onByHand={() => setByHand(true)}
          onLook={() => void found.refetch()}
          looking={found.isFetching}
        />
      ) : (
        <>
          {choices.length === 0 ? (
            <LookAgain onLook={() => void found.refetch()} looking={found.isFetching}>
              Ollama and LM Studio do not answer on this computer. Start one of them, then look again.
            </LookAgain>
          ) : null}
          <label className="conn-field" htmlFor={ids.url}>
            Address
          </label>
          <input id={ids.url} className="conn-input" type="url" inputMode="url" spellCheck={false} value={url} onChange={(e) => setUrl(e.target.value)} onKeyDown={onKey} />
          <p className={urlOk ? "conn-meta" : "conn-error"}>
            {urlOk ? "Ollama listens on 127.0.0.1:11434, LM Studio on 127.0.0.1:1234." : "Use an address on this computer, such as " + DEFAULT_LOCAL_URL + "."}
          </p>
          <label className="conn-field" htmlFor={ids.local}>
            Model
          </label>
          <input id={ids.local} className="conn-input" spellCheck={false} placeholder="llama3.1" value={local} onChange={(e) => setLocal(e.target.value)} onKeyDown={onKey} />
          <p className="conn-meta">As the model server names it.</p>
          {choices.length > 0 ? (
            <button type="button" className="text-action ask-model-other" onClick={() => setByHand(false)}>
              Pick from the list
            </button>
          ) : null}
        </>
      )}

      <section className="ask-model-sends" aria-label="What leaves this computer">
        <p className="ask-model-sends-title">What leaves this computer</p>
        <p>{forBots ? botSendsLine(where, localUrl) : sendsLine(where, localUrl)}</p>
        <p>{alsoLine(where, forBots)}</p>
        {/* Their chats are in words: what a bot wrote about a file goes along, the file does not (DECISIONS 393). */}
        {moves ? <p>{moves}</p> : null}
        {webEnds ? <p>{WEB_NEEDS_CLAUDE}</p> : null}
      </section>

      {/* One model at a time, and no key kept that nothing uses. */}
      {keySet && where !== "anthropic" ? (
        <p className="conn-meta">Semper removes your Anthropic API key from your keychain. To go back to Claude, paste it again.</p>
      ) : null}
      {set.isError ? (
        <p className="conn-error" role="alert">
          {reason(set.error) || "Semper could not set up the model."}
        </p>
      ) : null}
      <div className="conn-form-actions">
        <button type="button" className="button button-primary" disabled={!ready || set.isPending} onClick={submit}>
          {set.isPending ? "Checking" : on ? "Save" : "Turn on"}
        </button>
        {onCancel ? (
          <button type="button" className="button button-quiet" onClick={onCancel}>
            Cancel
          </button>
        ) : null}
        {canTurnOff && on ? (
          <button type="button" className="text-action ask-model-off" disabled={set.isPending} onClick={turnOff}>
            Turn off
          </button>
        ) : null}
      </div>
    </div>
  );
}

/** Who pays for it, and who else gets something. */
function alsoLine(where: Where, forBots: boolean): string {
  if (forBots) {
    if (where === "anthropic") return "Anthropic bills the tokens to your key. Each bot has a daily limit.";
    if (where === "codex") return "It uses the account Codex is signed in with. Each bot has a daily limit.";
    return "What a bot does with a connector goes to that connector.";
  }
  if (where === "anthropic") return "Nothing goes to any agent. Each answer says about how many tokens it used, which Anthropic bills to your key.";
  if (where === "codex") return "Nothing goes to any agent. Each answer says about how many tokens it used.";
  return "Nothing goes to any agent.";
}

/**
 * The Codex on this computer (DECISIONS 395): nothing to type or paste. Once
 * it is on, its models are here to pick from. When it cannot be used, why and
 * what to do, and a button to look again.
 */
function CodexPick({ id, codex, model, now, forBots, onPick, onLook, looking }: {
  id: string;
  codex: InstalledAgent | undefined;
  model: string;
  /** The model that is on. */
  now: string;
  forBots: boolean;
  onPick: (model: string) => void;
  onLook: () => void;
  looking: boolean;
}) {
  if (codex?.state !== InstalledAgentState.READY) {
    return (
      <LookAgain onLook={onLook} looking={looking}>
        {looking ? "Looking for Codex." : codex?.line || "Semper could not look for Codex on this computer."}
      </LookAgain>
    );
  }
  const models = codex.models;
  return (
    <>
      <p className="conn-meta">
        {forBots
          ? "Codex only does the thinking. Your bot stays in Semper, asks you before it changes anything, and gets none of Codex's own tools or settings."
          : "Codex only does the thinking: it gets none of its own tools or settings here."}
      </p>
      {models.length > 0 ? (
        <>
          <label className="conn-field" htmlFor={id}>
            Model
          </label>
          <select id={id} className="conn-input" value={model} onChange={(e) => onPick(e.target.value)}>
            {now && !models.some((m) => m.id === now) ? <option value={now}>{now}, not offered now</option> : null}
            {models.map((m) => (
              <option key={m.id} value={m.id}>
                {m.name || m.id}
                {m.first ? ", Codex's first choice" : ""}
              </option>
            ))}
          </select>
        </>
      ) : now ? null : (
        <p className="conn-meta">It starts with the model Codex offers first. Pick another in Settings, Ask Semper.</p>
      )}
    </>
  );
}

/** A line that says what is missing, and the button that asks again. */
function LookAgain({ onLook, looking, children }: { onLook: () => void; looking: boolean; children: ReactNode }) {
  return (
    <div className="ask-model-look">
      <p className="conn-meta">{children}</p>
      <button type="button" className="button" disabled={looking} onClick={onLook}>
        {looking ? "Looking" : "Look again"}
      </button>
    </div>
  );
}

/** The models on this computer, by server (DECISIONS 363). One that cannot use tools is listed, and cannot be picked. */
function LocalPick({ id, choices, choice, forBots, onPick, onByHand, onLook, looking }: {
  id: string;
  choices: LocalChoice[];
  choice: LocalChoice | undefined;
  forBots: boolean;
  onPick: (key: string) => void;
  onByHand: () => void;
  onLook: () => void;
  looking: boolean;
}) {
  const names = [...new Set(choices.map((c) => c.server.name || "Model server"))];
  const room = choice ? localRoom(choice, forBots) : "";
  const option = (c: LocalChoice) => (
    <option key={c.key} value={c.key} disabled={c.model.noTools}>
      {c.label}
    </option>
  );
  return (
    <>
      {choices.every((c) => c.model.noTools) ? (
        <LookAgain onLook={onLook} looking={looking}>
          {names.join(" and ")} {names.length === 1 ? "has" : "have"} no model that can use tools, and Semper needs one that can. Get one in {names.join(" or ")}, then look again.
        </LookAgain>
      ) : null}
      <label className="conn-field" htmlFor={id}>
        Model
      </label>
      <select id={id} className="conn-input" value={choice?.key ?? ""} onChange={(e) => onPick(e.target.value)}>
        <option value="" disabled>
          Pick a model
        </option>
        {names.length === 1
          ? choices.map(option)
          : names.map((n) => (
              <optgroup key={n} label={n}>
                {choices.filter((c) => (c.server.name || "Model server") === n).map(option)}
              </optgroup>
            ))}
      </select>
      {room ? <p className="conn-meta">{room}</p> : null}
      <button type="button" className="text-action ask-model-other" onClick={onByHand}>
        Use another address
      </button>
    </>
  );
}
