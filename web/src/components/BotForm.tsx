import { useId, useRef, useState, type FormEvent, type ReactNode } from "react";
import { ConnectError } from "@connectrpc/connect";
import { BotConnectorState, type ListSemperBotsResponse, type SemperBot } from "../gen/semper/v1/semper_pb";
import { MAX_BOT_JOB, MAX_BOT_NAME, NEW_BOT, botModelName, dailyChoices, dailyWords, draftOf } from "../lib/bots";
import { useSaveSemperBot } from "../lib/data";
import { useNow } from "../lib/now";
import { AskModelSetup } from "./AskModelSetup";
import { AddConnector, ConnectorChoice, type AddingConnector } from "./BotConnectors";
import { ScheduleFields, SchedulePreview, useSchedule } from "./Schedule";

interface Props {
  setup: ListSemperBotsResponse;
  /** The bot to change; none to make one. */
  bot?: SemperBot;
  /** The bot is kept, with the key its page has. */
  onSaved: (b: SemperBot) => void;
  /** It is on its way to the bot's page. */
  leaving?: boolean;
  children?: ReactNode;
}

/**
 * New bot, and a bot's settings (DECISIONS 339): a name and a job are all it
 * needs. When it runs and what it may use come next, each with a safe first
 * answer; the model and the daily limit are folded away with theirs. Without
 * a model there is nothing to think with, so that comes first.
 */
export function BotForm({ setup, bot, onSaved, leaving = false, children }: Props) {
  const uid = useId();
  const field = (s: string) => `${uid}-${s}`;
  const now = useNow();
  const save = useSaveSemperBot();
  const { connectors, models } = setup;
  const [draft, setDraft] = useState(() => (bot ? draftOf(bot, connectors) : NEW_BOT));
  const change = (part: Partial<typeof draft>) => setDraft((d) => ({ ...d, ...part }));
  const [scheduled, setScheduled] = useState((bot?.schedule ?? "") !== "");
  const when = useSchedule(bot?.schedule, bot?.timeZone, scheduled);
  const [adding, setAdding] = useState(false);
  // Make the bot also adds the connector that is picked and not added yet:
  // without it the bot would be made without, and nobody would know
  // (DECISIONS 367).
  const box = useRef<AddingConnector>(null);
  const [first, setFirst] = useState(false);
  const cancelled = useRef(false);
  const [note, setNote] = useState("");

  const where = setup.model?.where ?? "";
  const claude = models.length > 0;
  const model = claude ? draft.model || setup.defaultModel : "";
  const tokens = draft.dailyTokens || Number(setup.defaultDailyTokens);
  const modelName = botModelName(model, models, setup.model?.modelName ?? "");
  const canSave = where !== "" && draft.name.trim() !== "" && draft.job.trim() !== "" && (!scheduled || when.ok) && !save.isPending && !first && !leaving;
  const toggle = (id: string) =>
    change({ connectorIds: draft.connectorIds.includes(id) ? draft.connectorIds.filter((x) => x !== id) : [...draft.connectorIds, id] });

  const onSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (!canSave) return;
    setNote("");
    let { connectorIds } = draft;
    if (adding && box.current && !box.current.empty()) {
      cancelled.current = false;
      setFirst(true);
      const added = await box.current.add();
      setFirst(false);
      if (!added || cancelled.current) return;
      if (added.state === BotConnectorState.SIGNED_OUT) {
        setNote(`${added.name} needs you to sign in. Do that first, or ${bot ? "save" : "make the bot"} now and sign in later.`);
        return;
      }
      connectorIds = [...connectorIds, added.id];
    }
    save.mutate(
      {
        bot: {
          id: bot?.id ?? "",
          name: draft.name.trim(),
          job: draft.job.trim(),
          model,
          schedule: scheduled ? when.schedule : "",
          timeZone: scheduled ? when.zone : "",
          schedulePaused: scheduled && (bot?.schedulePaused ?? false),
          web: draft.web && setup.webAvailable,
          seesBots: draft.seesBots,
          connectorIds,
          dailyTokens: BigInt(tokens),
        },
        baseVersion: bot?.version,
      },
      { onSuccess: (b) => b && onSaved(b) },
    );
  };

  return (
    <form className="column page group-new bot-form" aria-label={bot ? `Edit ${bot.name}` : "New bot"} onSubmit={(e) => void onSubmit(e)} noValidate>
      {bot ? null : (
        <p className="settings-lead">
          A bot of your own runs in Semper, on this computer. It asks you before it changes anything, and it cannot touch your files. It stops while
          the computer sleeps.
        </p>
      )}
      {setup.model?.whyNot ? <p className="bot-note">{setup.model.whyNot}</p> : null}
      {where === "" && setup.model ? (
        <section className="bot-first" aria-label="First, a model">
          <h2>First, a model to think with</h2>
          <AskModelSetup model={{ ...setup.model, available: true }} forBots />
        </section>
      ) : null}

      <div className="field">
        <label htmlFor={field("name")}>Name</label>
        <input
          id={field("name")}
          className="input"
          value={draft.name}
          maxLength={MAX_BOT_NAME}
          placeholder="triage"
          autoFocus={where !== ""}
          onChange={(e) => change({ name: e.target.value })}
        />
      </div>
      <div className="field">
        <label htmlFor={field("job")}>Job</label>
        <textarea
          id={field("job")}
          className="input bot-job"
          rows={5}
          maxLength={MAX_BOT_JOB}
          value={draft.job}
          placeholder="Read our open issues each morning. Tell me which ones need a person, and close what is done."
          onChange={(e) => change({ job: e.target.value })}
        />
        <p className="field-note">What it is for, in your own words. It reads this before every run.</p>
      </div>

      <fieldset className="field">
        <legend>When it runs</legend>
        <div className="segmented">
          <label className="segment">
            <input type="radio" name={field("when")} checked={!scheduled} onChange={() => setScheduled(false)} />
            <span>When I write to it</span>
          </label>
          <label className="segment">
            <input type="radio" name={field("when")} checked={scheduled} onChange={() => setScheduled(true)} />
            <span>On a schedule too</span>
          </label>
        </div>
      </fieldset>
      {scheduled ? (
        <div className="bot-schedule">
          <ScheduleFields when={when} label="Runs" />
          <SchedulePreview when={when} now={now} next="Next runs" list="Next 5 runs" at />
        </div>
      ) : null}

      <fieldset className="field">
        <legend>What it may use</legend>
        <ul className="bot-uses" aria-label="What it may use">
          {setup.webAvailable ? (
            <li className="bot-use">
              <label className="bot-use-pick">
                <input type="checkbox" checked={draft.web} onChange={(e) => change({ web: e.target.checked })} />
                <span className="bot-use-name">The web</span>
              </label>
              <div className="bot-use-more">
                <p className="field-note">It searches and reads pages through Anthropic. It only reads, so it does not ask.</p>
              </div>
            </li>
          ) : null}
          <li className="bot-use">
            <label className="bot-use-pick">
              <input type="checkbox" checked={draft.seesBots} onChange={(e) => change({ seesBots: e.target.checked })} />
              <span className="bot-use-name">What my other agents did</span>
            </label>
            <div className="bot-use-more">
              <p className="field-note">Their runs, reports and open questions, as Semper has them. What it reads goes to its model.</p>
            </div>
          </li>
          {connectors.map((c) => (
            <ConnectorChoice key={c.id} c={c} on={draft.connectorIds.includes(c.id)} onToggle={() => toggle(c.id)} />
          ))}
        </ul>
        {adding ? (
          <AddConnector
            ref={box}
            onDone={(added) => {
              setAdding(false);
              if (!added) cancelled.current = true;
              // Added here, so it is for this bot.
              if (added) setDraft((d) => ({ ...d, connectorIds: [...d.connectorIds, added.id] }));
            }}
          />
        ) : (
          <button type="button" className="button bot-add" onClick={() => setAdding(true)}>
            Add a connector
          </button>
        )}
        <p className="field-note">Every bot can also ask you a question, and suggest work for your other agents. Both wait for you.</p>
      </fieldset>

      {where === "" ? null : (
        <details className="bot-model">
          <summary>
            {modelName || "The model on this computer"}, up to {dailyWords(tokens)}
          </summary>
          <div className="field-row">
            {claude ? (
              <div className="field">
                <label htmlFor={field("model")}>Model</label>
                <select id={field("model")} className="input" value={model} onChange={(e) => change({ model: e.target.value })}>
                  {models.map((m) => (
                    <option key={m.id} value={m.id}>
                      {m.name}
                    </option>
                  ))}
                </select>
                <p className="field-note">{models.find((m) => m.id === model)?.line}</p>
              </div>
            ) : null}
            <div className="field">
              <label htmlFor={field("tokens")}>Daily limit</label>
              <select id={field("tokens")} className="input" value={tokens} onChange={(e) => change({ dailyTokens: Number(e.target.value) })}>
                {dailyChoices(tokens).map((n) => (
                  <option key={n} value={n}>
                    {dailyWords(n)}
                  </option>
                ))}
              </select>
              <p className="field-note">Past it, the bot stops until tomorrow.</p>
            </div>
          </div>
        </details>
      )}

      {save.error ? (
        <p className="field-error" role="alert">
          {ConnectError.from(save.error).rawMessage}
        </p>
      ) : null}
      {note ? (
        <p className="field-note" role="status">
          {note}
        </p>
      ) : null}
      <div className="deadline-form-actions">
        <button type="submit" className="button button-primary" disabled={!canSave}>
          {save.isPending || first || leaving ? (bot ? "Saving" : "Making it") : bot ? "Save" : "Make the bot"}
        </button>
        {children}
      </div>
    </form>
  );
}
