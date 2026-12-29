import { useEffect, useId, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import {
  AskAction,
  InterruptKind,
  InterruptState,
  type Ask,
  type AskForm,
  type AskFormField,
  type AskOption,
  type Draft,
  type Interrupt,
} from "../gen/semper/v1/semper_pb";
import { isTyped, useAnswers, useLocalAnswer, type Choice } from "../lib/answers";
import { hiddenBySetAside, type LocalAside } from "../lib/aside";
import { approveLabel, askView, handedOver, mineLine, riskLine, type AskView, type LocalAnswer } from "../lib/asks";
import { NOTE_HELD } from "../lib/official";
import { useSnapshot } from "../lib/data";
import { providerOf, workspaceOf } from "../lib/handoff";
import { setFolded, useFolded } from "../lib/folds";
import { useCountdownClock, useNow } from "../lib/now";
import { picksChoice, picksOf, togglePick, typePick, type PickForm, type StepPicks } from "../lib/picks";
import { toDate } from "../lib/proto";
import { useLocalAside, useSetAside } from "../lib/setaside";
import { clock, dayClock } from "../lib/time";
import { toolFor, toolsIn, type ToolId } from "../lib/tools";
import { clearDraftEdits, editDraft, getDraftEdits, useDraftEdits } from "../lib/draftEdits";
import { setDraft } from "../lib/drafts";
import { draftProblem, editOf, isEdited, onScreen, splitAddresses, type DraftEdits, type EmailField } from "../lib/email";
import { runBatch } from "../lib/askBatch";
import { approvalDetails } from "../lib/askDetails";
import { AskBatch } from "./AskBatch";
import { AskChange, CHANGE_BOX, changeDraftKey } from "./AskChange";
import { AskDetails } from "./AskDetails";
import { ChevronGlyph, MailGlyph } from "./Icons";
import { LightShape } from "./Light";
import { OpenInApp } from "./OpenInApp";
import { inAppLine } from "../lib/connector";
import { phoneBridge } from "../lib/phone";
import { AsideButtons, AsideDoneLine, AsideStatus, asideBusy, useAsideKeys } from "./SetAside";
import { LinkedText } from "./LinkMark";
import { ToolChip, ToolIcon } from "./ToolIcon";

const ASK_WORDS: Record<string, string> = {
  choice: "Choose an answer",
  permission: "Approve or deny",
  sign_in: "Sign in",
  secret: "Share a secret",
  email_draft: "Send a draft",
  computer: "Take over its computer",
  connect: "Connect an app",
};

/** What an ask wants, in a few words. Unknown kinds still read as an ask; a form with no password, code or secret is not a sign-in. */
export function askWords(kind: string, form?: AskForm): string {
  if (kind === "sign_in" && form && form.fields.length > 0 && !isLogin(form)) return "Fill in a form";
  return ASK_WORDS[kind] ?? "Answer an ask";
}

/** The service an ask is about: the daemon's, else one its words name. */
export function askService(ask: Ask | undefined): ToolId | undefined {
  if (!ask) return undefined;
  if (ask.service?.id) return toolFor(ask.service.id) ?? toolFor(ask.service.name);
  return toolsIn([ask.prompt, ...ask.details.map((d) => d.value)].join("\n"))[0];
}

export interface AskState {
  view: AskView;
  interrupt: Interrupt | undefined;
  answer: (choice: Choice) => void;
  undo: () => void;
  answerNow: () => void;
  /** After an unknown answer: read the asks again. */
  recheck: () => void;
  /** The Console workspace "Open in Claude" lands in; empty is the Default workspace. */
  workspace: string;
  /** The provider's app, by name: "Claude". */
  provider: string;
}

/** An ask's state: what it shows, and what you can do with it. `handed`: the agent picked your answer up. */
export function useAsk(ask: Ask | undefined, interrupt: Interrupt | undefined, provider: string, handed = false): AskState {
  const answers = useAnswers();
  const snap = useSnapshot();
  const answer = useLocalAnswer(ask?.entryId ?? interrupt?.ask?.entryId);
  const local = handed ? handedOver(answer) : answer;
  const view = askView({ ask, interrupt, local, readAt: snap.dataUpdatedAt, provider });
  // Your edits to a draft go with its answer, and so do words not sent yet; once it is answered they are done with.
  const editsId = interrupt?.id ?? local?.interruptId;
  const finished = view.kind === "done" || view.kind === "closed";
  useEffect(() => {
    if (finished && editsId) {
      clearDraftEdits(editsId);
      setDraft(changeDraftKey(editsId), "");
    }
  }, [finished, editsId]);
  return {
    view,
    interrupt,
    answer: (choice) => {
      if (!interrupt) return;
      const draft = interrupt.ask?.draft ?? ask?.draft;
      if (choice.action === AskAction.SEND_DRAFT && draft?.platform === "email") {
        // Send sends the email as it stands on screen, and only once it can go.
        const edits = getDraftEdits(interrupt.id);
        if (draftProblem(draft, edits)) return;
        if (isEdited(draft, edits)) choice = { ...choice, draft: editOf(draft, edits) };
      }
      answers.answer(interrupt, choice);
    },
    undo: () => interrupt && answers.undo(interrupt.id),
    answerNow: () => interrupt && answers.answerNow(interrupt.id),
    recheck: () => void snap.refetch(),
    // The hand-off uses the interrupt's entry, so its bot key names the provider.
    workspace: workspaceOf(snap.data?.providers, providerOf(interrupt?.botKey ?? "")),
    provider,
  };
}

/** One row of answers: an option, or approve and deny on an approval. */
interface Row {
  key: string;
  label: string;
  /** Shown under the label when it says more than the label. */
  sub: string;
  primary: boolean;
  choice: Choice;
  /** Off for now: an edited draft that cannot go as it stands. */
  off?: boolean;
}

const SKIP: Choice = { action: AskAction.SKIP, values: [], label: "" };

function optionRows(options: readonly AskOption[]): Row[] {
  return options.map((o) => ({
    key: o.value,
    label: o.label,
    sub: o.value && o.value !== o.label ? o.value : "",
    primary: o.primary,
    choice: { action: AskAction.CHOOSE, values: [o.value], label: o.label },
  }));
}

function verbRow(key: string, label: string, action: AskAction, primary: boolean): Row {
  return { key, label, sub: "", primary, choice: { action, values: [], label } };
}

/** The rows an ask Semper can answer offers: its options, then the yes and no it takes. */
function answerRows(v: Extract<AskView, { kind: "choose" }>): Row[] {
  const rows = optionRows(v.options);
  if (v.send) rows.push(verbRow("send", "Send it", AskAction.SEND_DRAFT, true));
  if (v.discard) rows.push(verbRow("discard", "Discard", AskAction.DISCARD, false));
  if (v.approve) rows.push(verbRow("approve", approveLabel(v.askKind), AskAction.APPROVE, true));
  // On a connect request, Skip is the other answer, so it is a row too (DECISIONS 076).
  if (v.skip && v.askKind === "connect") rows.push(verbRow("skip", "Skip", AskAction.SKIP, false));
  if (v.deny) rows.push(verbRow("deny", "Deny", AskAction.DENY, false));
  return rows;
}

/** The rows a view shows, if any. */
function rowsOf(v: AskView): Row[] {
  switch (v.kind) {
    case "choose":
      return answerRows(v);
    case "holding":
    case "pending":
      return optionRows(v.options);
    default:
      return [];
  }
}

function typing(target: EventTarget | null): boolean {
  return target instanceof HTMLElement && target.closest("input, textarea, select, [contenteditable]:not([contenteditable='false'])") !== null;
}

/**
 * A digit picks the row with that number: while it waits for you, or to
 * change your answer in the Undo window. Never on a choice with several picks
 * or steps: one key cannot say which step, and it answers with Send answer.
 */
function pickByDigit(state: AskState, key: string): boolean {
  if (!/^[1-9]$/.test(key)) return false;
  const v = state.view;
  if (v.kind !== "choose" && v.kind !== "holding") return false;
  if (v.form) return false;
  const row = rowsOf(v)[Number(key) - 1];
  if (!row) return false;
  state.answer(row.choice); // Send on a draft that cannot go yet does nothing (useAsk)
  return true;
}

/**
 * The keys inside an ask (DESIGN 7.3): 1 to 9 pick an option, R goes to the
 * box that says what to change (DECISIONS 167). S is Not now and X is Dismiss
 * (components/SetAside.tsx); Skip has no key, so one key never answers the
 * agent when you meant later (DECISIONS 056). Never with a modifier, a held
 * key, or inside a text box.
 */
export function askKeys(state: AskState) {
  return (e: KeyboardEvent<HTMLElement>) => {
    if (e.metaKey || e.ctrlKey || e.altKey || e.repeat || typing(e.target)) return;
    const v = state.view;
    const k = e.key.toLowerCase();
    if (pickByDigit(state, k)) {
      e.preventDefault();
      e.stopPropagation();
    } else if (k === "r" && (v.kind === "choose" || v.kind === "cannot") && (v.reply || v.change)) {
      const box = e.currentTarget.querySelector<HTMLTextAreaElement>(CHANGE_BOX);
      if (!box) return;
      e.preventDefault();
      box.focus();
    }
  };
}

/** "Press 1 or 2 to answer." Nothing in the phone app: a phone has no keys to press (DECISIONS 247). */
function keyHint(n: number): string {
  if (n <= 0 || phoneBridge()) return "";
  if (n === 1) return "Press 1 to answer.";
  if (n === 2) return "Press 1 or 2 to answer.";
  return `Press 1 to ${Math.min(n, 9)} to answer.`;
}

function Rows({ rows, chosen, mode, onPick }: { rows: Row[]; chosen?: string; mode: "open" | "holding" | "pending"; onPick: (r: Row) => void }) {
  return (
    <div className="ask-rows" role="group" aria-label="Answers" data-mode={mode}>
      {rows.map((r, i) => {
        const selected = chosen !== undefined && r.key === chosen;
        return (
          <button
            key={r.key}
            type="button"
            className="ask-row-option"
            data-primary={r.primary || undefined}
            data-selected={selected || undefined}
            data-faded={mode !== "open" && !selected ? true : undefined}
            data-off={r.off || undefined}
            aria-pressed={mode === "open" ? undefined : selected}
            aria-keyshortcuts={i < 9 ? String(i + 1) : undefined}
            disabled={mode === "pending" || r.off}
            onClick={() => {
              if (!selected) onPick(r);
            }}
          >
            <span className="ask-mark" aria-hidden="true">
              {/* In flight, the chosen row's light breathes. */}
              {selected && mode === "pending" ? <LightShape state="working" /> : <span className="ask-radio" />}
            </span>
            <span className="ask-row-text">
              <span className="ask-row-label">{r.label}</span>
              {r.sub ? <span className="ask-row-sub">{r.sub}</span> : null}
            </span>
            {i < 9 ? (
              <span className="ask-key num" aria-hidden="true">
                {i + 1}
              </span>
            ) : null}
          </button>
        );
      })}
    </div>
  );
}

const NO_PICKS: StepPicks = { values: [], text: "" };

/**
 * A choice with several picks or in steps (DECISIONS 097): every step at
 * once, its question and its options as toggles (several where it allows,
 * else one), and a box for your own answer where it takes one. While your
 * answer waits out the Undo window, your picks stay, and nothing changes.
 */
function PickSteps({ form, picks, open, onChange }: { form: PickForm; picks: readonly StepPicks[]; open: boolean; onChange: (p: StepPicks[]) => void }) {
  return (
    <div className="ask-steps" role="group" aria-label="Answers" data-mode={open ? "open" : "holding"}>
      {form.steps.map((step, i) => {
        const p = picks[i] ?? NO_PICKS;
        const own = form.inSteps ? `Your own answer: ${step.prompt}` : "Your own answer";
        return (
          <div key={i} className="ask-step" role={form.inSteps ? "group" : undefined} aria-label={form.inSteps ? step.prompt : undefined}>
            {form.inSteps ? (
              <p className="ask-step-head">
                <span className="ask-step-prompt">{step.prompt}</span>
                <span className="ask-step-how">{step.multiSelect ? "Pick any." : "Pick one."}</span>
              </p>
            ) : null}
            <div className="ask-rows" role={step.multiSelect ? undefined : "radiogroup"} aria-label={step.multiSelect ? undefined : step.prompt || "Options"}>
              {step.options.map((o, j) => {
                const on = p.values.includes(o.value);
                return (
                  <button
                    key={`${o.value}-${j}`}
                    type="button"
                    className="ask-row-option"
                    role={step.multiSelect ? "checkbox" : "radio"}
                    aria-checked={on}
                    data-primary={o.primary || undefined}
                    data-selected={on || undefined}
                    data-faded={!open && !on ? true : undefined}
                    disabled={!open}
                    onClick={() => onChange(togglePick(form, picks, i, o.value))}
                  >
                    <span className="ask-mark" aria-hidden="true">
                      <span className={step.multiSelect ? "ask-check" : "ask-radio"} />
                    </span>
                    <span className="ask-row-text">
                      <span className="ask-row-label">{o.label}</span>
                      {o.value && o.value !== o.label ? <span className="ask-row-sub">{o.value}</span> : null}
                    </span>
                  </button>
                );
              })}
            </div>
            {step.allowCustom ? (
              <input
                className="input ask-own"
                type="text"
                value={p.text}
                maxLength={4000}
                disabled={!open}
                placeholder={step.multiSelect ? "Add your own answer" : "Or type your own answer"}
                aria-label={own}
                onChange={(e) => onChange(typePick(form, picks, i, e.target.value))}
              />
            ) : null}
          </div>
        );
      })}
    </div>
  );
}

/** The verb of a held answer: "Skipping", "Sending the draft". */
function holdVerb(a: LocalAnswer): string {
  switch (a.action) {
    case AskAction.SKIP:
      return "Skipping";
    case AskAction.SEND_DRAFT:
      return a.draft ? "Sending your edited draft" : "Sending the draft";
    case AskAction.DISCARD:
      return "Discarding the draft";
    case AskAction.APPROVE:
      return a.label === approveLabel("connect") ? "Allowing it this time" : "Approving once";
    case AskAction.DENY:
      return "Denying";
    case AskAction.CHANGE:
      return a.label || "Sending your changes";
    case AskAction.SIGN_IN:
      return a.label === SENDING_FORM ? SENDING_FORM : "Signing in";
    case AskAction.GIVE_SECRET:
      return "Sending the secret";
    default:
      return "Answering";
  }
}

/** The label of an answer that sends a form that is not a sign-in. */
const SENDING_FORM = "Sending the form";

/** A sign-in: a form with a password, a one-time code or another secret. Any other form is just sent. */
function isLogin(form: AskForm): boolean {
  return form.fields.some((f) => f.secret || f.type === "password" || f.type === "otp");
}

/**
 * The input type for a field: masked when secret, except a one-time code, which is read off
 * another screen and typed in the clear.
 */
function inputType(f: AskFormField): string {
  switch (f.type) {
    case "otp":
      return "text";
    case "tel":
    case "date":
    case "number":
      return f.secret ? "password" : f.type;
    case "email":
      return f.secret ? "password" : "email";
  }
  return f.secret || f.type === "password" ? "password" : "text";
}

/** What a field is, for a password manager and the browser's autofill. */
function autoComplete(f: AskFormField, login: boolean): string {
  if (f.type === "otp") return "one-time-code";
  if (f.secret || f.type === "password") return "current-password";
  if (f.type === "tel") return "tel";
  return login ? "username" : "on";
}

/** A field that is filled in: a required checkbox must be ticked. */
function filled(f: AskFormField, value: string): boolean {
  return f.type === "checkbox" ? value === "true" : value.trim() !== "";
}

/** A field's value: what you typed, else the provider's default (never for a secret field). */
function valueOf(f: AskFormField, typed: Readonly<Record<string, string>>): string {
  return typed[f.id] ?? (f.secret ? "" : f.defaultValue);
}

interface FillProps {
  form: AskForm;
  /** "sign_in" or "secret". */
  kind: string;
  provider: string;
  typed: Readonly<Record<string, string>>;
  onType: (id: string, value: string) => void;
  save: boolean;
  onSave: (save: boolean) => void;
  /** While your answer waits out the Undo window: shown, not changed. */
  disabled: boolean;
  onSubmit: () => void;
}

/**
 * A sign-in form or a secret to give, filled in here: its
 * words, each field with its label (a password or a secret masked, with
 * autocomplete so a password manager can fill it), the default for a plain
 * field, Save in the provider where it offers it, and Sign in or Send. What
 * you type goes straight to the provider in one call; Semper keeps no copy.
 */
function FormFill({ form, kind, provider, typed, onType, save, onSave, disabled, onSubmit }: FillProps) {
  const base = useId();
  const secret = kind === "secret";
  const login = secret || isLogin(form);
  const ready = form.fields.length > 0 && form.fields.every((f) => !f.required || filled(f, valueOf(f, typed)));
  const offerSave = !secret && form.saveAvailable;
  return (
    <form
      className="ask-form"
      aria-label={secret ? "The secret" : login ? "Sign in" : "The form"}
      onSubmit={(e) => {
        e.preventDefault();
        if (ready && !disabled) onSubmit();
      }}
    >
      {form.instruction ? <p className="ask-form-words">{form.instruction}</p> : null}
      {secret && form.target ? <p className="ask-form-words">Goes to: {form.target}</p> : null}
      {form.fields.map((f, i) => (
        <FieldInput key={f.id} id={`${base}-${i}`} f={f} login={login} secret={secret} value={valueOf(f, typed)} disabled={disabled} onType={onType} />
      ))}
      {offerSave ? (
        <label className="ask-form-save">
          <input type="checkbox" checked={save} disabled={disabled} onChange={(e) => onSave(e.target.checked)} />
          <span>Save in {provider} so the agent can sign in by itself next time</span>
        </label>
      ) : null}
      <div className="ask-send">
        <button type="submit" className="button button-primary" disabled={!ready || disabled}>
          {login && !secret ? "Sign in" : "Send"}
        </button>
      </div>
      <p className="ask-form-note">Semper sends this straight to {provider} and keeps no copy.</p>
    </form>
  );
}

interface FieldProps {
  id: string;
  f: AskFormField;
  /** The form is a sign-in: its plain field is the account. */
  login: boolean;
  secret: boolean;
  value: string;
  disabled: boolean;
  onType: (id: string, value: string) => void;
}

/** One field of a form, drawn for its kind: a box to type in, a checkbox, or a pick from a list. */
function FieldInput({ id, f, login, secret, value, disabled, onType }: FieldProps) {
  const label = f.label || (secret ? "The secret" : "Value");
  if (f.type === "checkbox") {
    return (
      <label className="ask-form-check">
        <input type="checkbox" name={f.id} checked={value === "true"} required={f.required} disabled={disabled} onChange={(e) => onType(f.id, e.target.checked ? "true" : "")} />
        <span>{label}</span>
      </label>
    );
  }
  if (f.type === "select") {
    return (
      <div className="field ask-form-field">
        <label htmlFor={id}>{label}</label>
        <select id={id} className="input" name={f.id} required={f.required} disabled={disabled} value={value} onChange={(e) => onType(f.id, e.target.value)}>
          <option value="">Pick one</option>
          {f.options.map((o) => (
            <option key={o.value} value={o.value}>
              {o.label}
            </option>
          ))}
        </select>
      </div>
    );
  }
  return (
    <div className="field ask-form-field">
      <label htmlFor={id}>{label}</label>
      <input
        id={id}
        className="input"
        name={f.id}
        type={inputType(f)}
        inputMode={f.type === "otp" || f.type === "number" ? "numeric" : undefined}
        autoComplete={autoComplete(f, login)}
        autoCapitalize="off"
        spellCheck={false}
        maxLength={2000}
        required={f.required}
        disabled={disabled}
        value={value}
        onChange={(e) => onType(f.id, e.target.value)}
      />
    </div>
  );
}

/** A form Semper does not fill in here (yet): what it asks for, in one line. */
function FormAsks({ form }: { form: AskForm }) {
  const labels = form.fields.map((f) => f.label).filter(Boolean);
  return (
    <div className="ask-form" data-preview>
      {form.instruction ? <p className="ask-form-words">{form.instruction}</p> : null}
      {labels.length > 0 ? <p className="ask-form-words">It asks for: {labels.join(", ")}.</p> : null}
    </div>
  );
}

/** "Answering in 4 s", with Undo. */
function HoldLine({ answer, onUndo }: { answer: LocalAnswer; onUndo: () => void }) {
  const line = useRef<HTMLParagraphElement>(null);
  // A number key can answer while the end of a draft is out of view.
  useEffect(() => {
    if (line.current?.closest(".ask-dock")) line.current.scrollIntoView?.({ block: "nearest" });
  }, [answer]);
  const now = useCountdownClock(true);
  const left = answer.sendAt ? Math.max(1, Math.ceil((answer.sendAt.getTime() - now.getTime()) / 1000)) : 0;
  const whole = answer.sendAt ? Math.round((answer.sendAt.getTime() - answer.at.getTime()) / 1000) : 0;
  const verb = holdVerb(answer);
  return (
    <p className="ask-line" ref={line}>
      <span aria-hidden="true">
        {verb} in {left} s
      </span>
      <span className="sr-only" role="status">
        {verb === "Answering" ? `Answering ${answer.label}` : verb} in {whole} seconds. Undo takes it back.
      </span>
      <button type="button" className="text-action text-action-strong" onClick={onUndo}>
        Undo
      </button>
    </p>
  );
}

const PLATFORM_WORDS: Record<string, string> = { email: "Mail", slack: "Slack", meeting_chat: "Meeting chat", imessage: "iMessage" };

/** The rows a message box should have: the text's lines and one more, 4 to 16. */
function bodyRows(text: string): number {
  return Math.min(16, Math.max(4, text.split("\n").length + 1));
}

interface DraftProps {
  draft: Draft;
  /** Edit in place (an email Semper can send): the ask's interrupt and version, and whether your answer is on its way (shown, not changed). */
  edit?: { interruptId: string; hash: string; locked: boolean };
  /** Send is offered for this draft. */
  sendable: boolean;
  /** "Hermes". */
  provider: string;
}

/**
 * A draft like an email: Mail and the subject as its
 * title, From as the provider verified it (a choice when it verified
 * several), In reply to, To and Cc, the body, and the signature under it,
 * quieter, as text. An email Semper can send is edited in place: each field
 * reads as text until you change it, Edited says so, Undo edits brings the
 * draft back, and Send sends what you see. Anything else shows as text.
 */
export function DraftCard({ draft, edit, sendable, provider }: DraftProps) {
  const base = useId();
  const editing = edit !== undefined && draft.platform === "email";
  const edits = useDraftEdits(editing ? edit.interruptId : undefined);
  const e = onScreen(draft, edits);
  const edited = editing && isEdited(draft, edits);
  const problem = editing ? draftProblem(draft, edits) : "";
  const moved = edited && edits !== undefined && edit !== undefined && edits.hash !== edit.hash;
  const locked = edit?.locked ?? false;
  const set = (f: EmailField) => (value: string) => {
    if (editing) editDraft(edit.interruptId, edit.hash, f, value);
  };
  const id = (f: string) => `${base}-${f}`;
  const words = PLATFORM_WORDS[draft.platform] ?? draft.platform;

  const head: { key: string; label: string; value: ReactNode }[] = [];
  if (editing && draft.fromChoices.length >= 2) {
    head.push({
      key: "from",
      label: "From",
      value: (
        <span className="ask-draft-select">
          <select id={id("from")} className="ask-draft-input" value={e.from} disabled={locked} onChange={(x) => set("from")(x.target.value)}>
            {(draft.fromChoices.includes(draft.from) ? draft.fromChoices : [draft.from, ...draft.fromChoices]).map((a) => (
              <option key={a} value={a}>
                {a}
              </option>
            ))}
          </select>
          <ChevronGlyph />
        </span>
      ),
    });
  } else if (draft.from) {
    head.push({ key: "from", label: "From", value: draft.from });
  }
  if (draft.inReplyTo) head.push({ key: "reply", label: "In reply to", value: draft.inReplyTo });
  if (draft.forwarding) head.push({ key: "forward", label: "Forwarding", value: draft.forwarding });
  for (const [f, label] of [
    ["to", "To"],
    ["cc", "Cc"],
  ] as const) {
    if (editing) {
      head.push({
        key: f,
        label,
        value: (
          <input
            id={id(f)}
            className="ask-draft-input"
            type="text"
            autoComplete="off"
            spellCheck={false}
            placeholder="name@example.com"
            value={e[f]}
            disabled={locked}
            onChange={(x) => set(f)(x.target.value.replace(/[\r\n]+/g, " "))}
          />
        ),
      });
    } else if (e[f]) {
      head.push({ key: f, label, value: e[f] });
    }
  }
  if (draft.bcc.length > 0) head.push({ key: "bcc", label: "Bcc", value: draft.bcc.join(", ") });

  return (
    <div className="ask-draft" role="group" aria-label="The draft" data-editing={editing || undefined} data-edited={edited || undefined}>
      <div className="ask-draft-top">
        <span className="ask-draft-kind">
          {draft.platform === "email" ? <MailGlyph /> : draft.platform === "slack" ? <ToolIcon tool="slack" /> : null}
          {words}
        </span>
        {edited ? (
          <span className="ask-draft-edited">
            Edited
            {locked ? null : (
              <button type="button" className="text-action" onClick={() => clearDraftEdits(edit!.interruptId)}>
                Undo edits
              </button>
            )}
          </span>
        ) : null}
      </div>
      {editing ? (
        <input
          className="ask-draft-input ask-draft-subject"
          type="text"
          aria-label="Subject"
          placeholder="Subject"
          spellCheck
          value={e.subject}
          disabled={locked}
          onChange={(x) => set("subject")(x.target.value.replace(/[\r\n]+/g, " "))}
        />
      ) : draft.subject ? (
        <p className="ask-draft-subject">{draft.subject}</p>
      ) : null}
      {head.length > 0 ? (
        <dl className="ask-draft-head">
          {head.map((h) => (
            <div key={h.key} className="ask-draft-field">
              <dt>{editing && (h.key === "to" || h.key === "cc" || (h.key === "from" && draft.fromChoices.length >= 2)) ? <label htmlFor={id(h.key)}>{h.label}</label> : h.label}</dt>
              <dd>{h.value}</dd>
            </div>
          ))}
        </dl>
      ) : null}
      {editing ? (
        <textarea
          className="ask-draft-input ask-draft-body"
          aria-label="Message"
          placeholder="Write a message"
          rows={bodyRows(e.body)}
          spellCheck
          value={e.body}
          disabled={locked}
          onChange={(x) => set("body")(x.target.value)}
        />
      ) : draft.body ? (
        <p className="ask-draft-body">{draft.body}</p>
      ) : null}
      {draft.signature ? (
        <div className="ask-draft-signature" role="group" aria-label="Signature">
          {draft.signature}
        </div>
      ) : null}
      <div aria-live="polite">
        {problem && !locked ? <p className="ask-draft-problem">{problem}</p> : null}
        {moved && !locked ? <p className="ask-draft-note">{provider} changed this draft after you edited it. Undo edits to see its new version.</p> : null}
      </div>
      {sendable && !problem && !locked ? <p className="ask-draft-note">Send sends what you see here.</p> : null}
    </div>
  );
}

/** A draft in the thread's flow, compact: its subject and who it goes to, on one line. */
function DraftLine({ draft }: { draft: Draft }) {
  const title = draft.subject || draft.body.split("\n")[0] || "";
  const to = draft.to.join(", ");
  return (
    <p className="ask-record-draft">
      {title ? <span className="ask-record-draft-title">{title}</span> : null}
      {title && to ? " " : null}
      {to ? (
        <span className="ask-record-draft-to">
          To <LinkedText text={to} />
        </span>
      ) : null}
    </p>
  );
}

/** One line for an answer that landed: a light, what, and when. */
export function DoneLine({ v }: { v: Extract<AskView, { kind: "done" }> }) {
  return (
    <p className="ask-done" role="status">
      <span className="light-slot">
        <LightShape state="ran" />
      </span>
      <span>{v.line}</span>
      {v.at ? (
        <time className="ask-time num" dateTime={v.at.toISOString()}>
          {clock(v.at)}
        </time>
      ) : null}
    </p>
  );
}

interface BodyProps {
  state: AskState;
  botKey: string;
  botName: string;
  /** A quiet line after the key hint, like the skip warning on a choice. */
  hintExtra?: string;
  /** Leave out the "cannot" line, when the row around it already says why. */
  quietCannot?: boolean;
  /** Not now and Dismiss, after Open in Claude, while the ask waits for you. */
  aside?: ReactNode;
}

/**
 * An ask's answers and status, the same in the thread's dock, the Inbox and
 * the launcher. While it waits, a box under the answers says what to change
 * wherever the agent takes words (DECISIONS 167).
 */
export function AskBody({ state, botKey, botName, hintExtra, quietCannot = false, aside }: BodyProps) {
  const v = state.view;
  // Your picks on a choice with several picks or steps: kept through Undo and a refusal.
  const [picks, setPicks] = useState<StepPicks[]>([]);
  // What you type into a sign-in or a secret: kept through Undo, dropped once it is sent.
  const [typed, setTyped] = useState<Record<string, string>>({});
  const [save, setSave] = useState(true);
  const edits = useDraftEdits(state.interrupt?.id);
  const filling = v.kind === "choose" || v.kind === "holding";
  useEffect(() => {
    if (!filling) setTyped({});
  }, [filling]);
  const fill = (form: AskForm, kind: string, disabled: boolean) => (
    <FormFill
      form={form}
      kind={kind}
      provider={state.provider}
      typed={typed}
      onType={(id, value) => setTyped((t) => ({ ...t, [id]: value }))}
      save={save}
      onSave={setSave}
      disabled={disabled}
      onSubmit={() => {
        const values: Record<string, string> = {};
        for (const f of form.fields) {
          const value = valueOf(f, typed);
          if (value !== "") values[f.id] = value;
        }
        const secret = kind === "secret";
        state.answer({
          action: secret ? AskAction.GIVE_SECRET : AskAction.SIGN_IN,
          values: [],
          label: secret ? "Sending the secret" : isLogin(form) ? "Signing in" : SENDING_FORM,
          typed: { values, save: !secret && form.saveAvailable && save },
        });
      }}
    />
  );
  // The agent waits for an approval in its own app (DECISIONS 202): the ask says so, beside Open in Duet or Open in ChatGPT.
  const waitsInApp = inAppLine(providerOf(botKey), state.interrupt?.details);
  const footer = (extra: ReactNode, hint: string) => (
    <div className="ask-foot">
      {extra}
      <OpenInApp botKey={botKey} botName={botName} entryId={state.interrupt?.ask?.entryId} workspace={state.workspace} className="text-action" />
      {aside}
      {waitsInApp ? <span className="ask-hint">{waitsInApp}</span> : null}
      {hint ? <span className="ask-hint">{hint}</span> : null}
    </div>
  );
  const words = (w: { reply: boolean; change: boolean }) =>
    w.reply || w.change ? <AskChange state={state} botKey={botKey} botName={botName} mode={w.change ? "change" : "reply"} /> : null;
  const draftCard = (draft: Draft, sendable: boolean, locked: boolean) => (
    <DraftCard
      draft={draft}
      sendable={sendable}
      provider={state.provider}
      edit={sendable && state.interrupt ? { interruptId: state.interrupt.id, hash: state.interrupt.ask?.entryHash ?? "", locked } : undefined}
    />
  );
  // What saying yes does, from facts Semper has; nothing when it knows nothing (DECISIONS 209).
  const risk = riskLine(state.interrupt?.ask?.risk);
  const riskP = risk ? <p className="ask-risk">{risk}</p> : null;
  // What a yes would run or send, whole: you approve what you can read.
  const detailsP = <AskDetails details={approvalDetails(state.interrupt?.ask)} />;
  switch (v.kind) {
    case "choose": {
      const rows = rowsOf(v).map((r) => (r.choice.action === AskAction.SEND_DRAFT && v.draft && draftProblem(v.draft, edits) ? { ...r, off: true } : r));
      const picked = v.form ? picksChoice(v.form, picks) : undefined;
      // A secret request has no no of its own: the words box says it.
      const hint = v.form ? (v.form.inSteps ? "" : "Pick any.") : v.giveSecret && v.reply ? "To say no, say so below." : keyHint(rows.length);
      return (
        <div className="ask-body">
          {v.note ? (
            <p className="ask-note" role="alert">
              {v.note}
            </p>
          ) : null}
          {detailsP}
          {riskP}
          {v.draft ? draftCard(v.draft, v.send, false) : null}
          {v.fill && (v.signIn || v.giveSecret) ? fill(v.fill, v.giveSecret ? "secret" : "sign_in", false) : null}
          {v.form || v.fill ? null : <Rows rows={rows} mode="open" onPick={(r) => state.answer(r.choice)} />}
          {v.form ? (
            <>
              <PickSteps form={v.form} picks={picks} open onChange={setPicks} />
              <div className="ask-send">
                <button type="button" className="button button-primary" disabled={!picked} onClick={() => picked && state.answer(picked)}>
                  Send answer
                </button>
              </div>
            </>
          ) : null}
          {words(v)}
          {footer(
            v.skip && v.askKind !== "connect" ? (
              <button type="button" className="text-action" onClick={() => state.answer(SKIP)}>
                Skip
              </button>
            ) : null,
            [hint, hintExtra].filter(Boolean).join(" "),
          )}
        </div>
      );
    }
    case "holding": {
      const a = v.answer;
      return (
        <div className="ask-body">
          {detailsP}
          {v.draft && (a.action === AskAction.SEND_DRAFT || a.action === AskAction.DISCARD || a.action === AskAction.CHANGE) ? draftCard(v.draft, true, true) : null}
          {v.fill && (isTyped(a.action) || a.action === AskAction.SKIP) ? (
            // The form stays in view while what you typed, or your Skip, waits out Undo.
            fill(v.fill, a.action === AskAction.GIVE_SECRET ? "secret" : "sign_in", true)
          ) : v.form && a.action === AskAction.CHOOSE ? (
            <PickSteps form={v.form} picks={picksOf(v.form, a)} open={false} onChange={() => {}} />
          ) : v.form || rowsOf(v).length === 0 ? null : (
            <Rows rows={rowsOf(v)} chosen={a.action === AskAction.SKIP ? undefined : (a.values[0] ?? "")} mode="holding" onPick={(r) => state.answer(r.choice)} />
          )}
          <HoldLine answer={a} onUndo={state.undo} />
        </div>
      );
    }
    case "pending":
      return (
        <div className="ask-body">
          {v.options.length > 0 && !v.form ? (
            <Rows rows={rowsOf(v)} chosen={v.value} mode="pending" onPick={() => {}} />
          ) : (
            <p className="ask-line">
              <span className="light-slot">
                <LightShape state="working" />
              </span>
              {v.label || "Your answer"}
            </p>
          )}
          <span className="sr-only" role="status">
            Sending your answer.
          </span>
        </div>
      );
    case "done":
      return (
        <div className="ask-body">
          <DoneLine v={v} />
        </div>
      );
    case "cannot":
      return (
        <div className="ask-body">
          {detailsP}
          {riskP}
          {v.draft ? draftCard(v.draft, false, false) : null}
          {v.fill ? <FormAsks form={v.fill} /> : null}
          {quietCannot ? null : <p className="ask-why">{v.why}</p>}
          {words(v)}
          {footer(
            v.skip ? (
              <button type="button" className="text-action" onClick={() => state.answer(SKIP)}>
                Skip
              </button>
            ) : null,
            "",
          )}
        </div>
      );
    case "unknown":
      return (
        <div className="ask-body">
          <p className="ask-note" role="alert">
            {v.line}
          </p>
          {footer(
            <button type="button" className="text-action" onClick={state.recheck}>
              Check again
            </button>,
            "",
          )}
        </div>
      );
    case "closed":
      return null;
  }
}

/** True while an ask view still waits for you or for your answer. */
export function isWaiting(v: AskView): boolean {
  return v.kind === "choose" || v.kind === "cannot" || v.kind === "holding" || v.kind === "pending" || v.kind === "unknown";
}

interface RecordProps {
  ask: Ask;
  interrupt: Interrupt | undefined;
  provider: string;
  /** The message text, for an ask that is its own message. */
  text?: ReactNode;
  anchor: string;
  /** The agent picked your answer up from Semper. */
  handed?: boolean;
}

/**
 * An ask in the thread's flow: a compact record. While it waits, its answers
 * sit in the dock over the composer (AskDock); here it says so. Once answered,
 * one line says how.
 */
export function AskRecord({ ask, interrupt, provider, text, anchor, handed }: RecordProps) {
  const state = useAsk(ask, interrupt, provider, handed);
  const { revealed, reveal } = useSetAside();
  const now = useNow();
  const v = state.view;
  const service = askService(ask);
  const snoozedUntil = interrupt?.state === InterruptState.SNOOZED && !revealed.has(interrupt.id) ? toDate(interrupt.snoozedUntil) : undefined;
  if (interrupt && snoozedUntil) {
    // Not now hides it from the dock too, until it comes back or you ask for it.
    return (
      <div className="ask-record" id={anchor} tabIndex={-1} data-state="snoozed">
        <p className="ask-record-head" data-quiet>
          <span className="ask-record-what">
            Not now: {askWords(ask.kind, ask.form)}. It comes back at {dayClock(snoozedUntil, now)}.
          </span>
          {service ? <ToolChip tool={service} /> : null}
          <button
            type="button"
            className="text-action ask-record-go"
            onClick={() => {
              reveal(interrupt.id);
              setFolded(interrupt.id, false);
              requestAnimationFrame(() => document.getElementById(ASK_DOCK_ID)?.focus());
            }}
          >
            Answer now
          </button>
        </p>
      </div>
    );
  }
  const waiting = isWaiting(v);
  return (
    <div className="ask-record" id={anchor} tabIndex={-1} data-state={waiting ? "waiting" : v.kind}>
      {waiting ? (
        <p className="ask-record-head">
          <span className="light-slot">
            <LightShape state="needs" />
          </span>
          <span className="ask-record-what">Needs you: {askWords(ask.kind, ask.form)}</span>
          {service ? <ToolChip tool={service} /> : null}
          <button
            type="button"
            className="text-action ask-record-go"
            onClick={() => {
              // Brought here to answer: a folded dock opens.
              if (interrupt) setFolded(interrupt.id, false);
              document.getElementById(ASK_DOCK_ID)?.focus();
            }}
          >
            Answer below
          </button>
        </p>
      ) : v.kind === "closed" ? (
        <p className="ask-record-head" data-quiet>
          <span className="ask-record-what">Asked: {askWords(ask.kind, ask.form)}</span>
          {service ? <ToolChip tool={service} /> : null}
        </p>
      ) : null}
      {/* A draft stays one line here: its subject and who it goes to. */}
      {ask.draft ? <DraftLine draft={ask.draft} /> : null}
      {/* While it waits, the dock shows the question; here it stays one line. */}
      {text && !waiting && !ask.draft ? <div className="ask-record-text">{text}</div> : null}
      {v.kind === "done" ? <DoneLine v={v} /> : null}
    </div>
  );
}

export const ASK_DOCK_ID = "ask-dock";

const OPEN = new Set([InterruptState.OPEN, InterruptState.RESOLVING]);

/** An agent's open asks, oldest first. Snoozed ones wait, unless you brought them back. */
export function openAsks(interrupts: readonly Interrupt[], botKey: string, revealed: ReadonlySet<string> = new Set()): Interrupt[] {
  return interrupts
    .filter((i) => i.botKey === botKey && i.kind === InterruptKind.APPROVAL && i.ask && (OPEN.has(i.state) || (i.state === InterruptState.SNOOZED && revealed.has(i.id))))
    .sort((a, b) => (toDate(a.createdAt)?.getTime() ?? 0) - (toDate(b.createdAt)?.getTime() ?? 0));
}

interface DockProps {
  interrupts: readonly Interrupt[];
  botKey: string;
  botName: string;
  provider: string;
}

/** How long your answer stays, as one line, once it landed (the dock and the Inbox). */
export const DONE_SHOWN_MS = 10_000;

/** Your answers that landed in the last few seconds: their asks left the snapshot, so they show as one line. */
export function useRecentlyAnswered(stillOpen: ReadonlySet<string>): LocalAnswer[] {
  const { all } = useAnswers();
  const landed = all.filter((a) => !stillOpen.has(a.interruptId) && (a.phase === "queued" || a.phase === "delivered" || a.phase === "confirmed"));
  const now = useCountdownClock(landed.length > 0);
  return landed.filter((a) => now.getTime() - a.at.getTime() < DONE_SHOWN_MS);
}

export function answeredLine(a: LocalAnswer): string {
  // The Inbox does not hear when the agent takes it, so it says what stays true.
  if (a.note === NOTE_HELD) return `${mineLine(a)}. The agent gets it when it checks in.`;
  return a.note ? `${mineLine(a)}. ${a.note}` : mineLine(a);
}

/**
 * The ask waiting on you, docked over the composer like a pending question:
 * its options as rows (1 to 9 pick, also from anywhere on the page outside a
 * text box), the box that says what to change, and Skip and Open in its app
 * under them. Once your answer lands it folds to one line for a few seconds.
 */
export function AskDock({ interrupts, botKey, botName, provider }: DockProps) {
  const snap = useSnapshot();
  const setAside = useSetAside();
  const hidden = hiddenBySetAside(setAside.all, snap.dataUpdatedAt);
  const asks = openAsks(interrupts, botKey, setAside.revealed).filter((i) => !hidden.has(i.id));
  const first = asks[0];
  const { all } = useAnswers();
  // Your latest answer to this agent, to show it landing after its ask left the snapshot.
  const mineLatest = all.filter((a) => a.botKey === botKey).at(-1);
  const recentDone =
    !first && mineLatest && mineLatest.phase !== "holding" && mineLatest.phase !== "rejected" && mineLatest.phase !== "unknown" ? mineLatest : undefined;
  // Or an ask of this agent you just set aside.
  const asideLatest: LocalAside | undefined = !first ? setAside.all.filter((a) => a.botKey === botKey && a.isAsk && a.phase === "sent").at(-1) : undefined;
  const now = useCountdownClock(recentDone !== undefined || asideLatest !== undefined);
  // Two or more of this run's asks Semper can approve or deny: one review for them (DECISIONS 206).
  const [oneByOne, setOneByOne] = useState<ReadonlySet<string>>(new Set());
  const batch = first && !oneByOne.has(first.runId) ? runBatch(interrupts, first.runId, all) : [];
  if (first && batch.length >= 2 && batch.some((i) => i.id === first.id)) {
    return (
      <section className="ask-dock" id={ASK_DOCK_ID} tabIndex={-1} aria-label={`${botName} asks`} data-state="batch">
        <AskBatch asks={batch} botName={botName} onOneByOne={() => setOneByOne((s) => new Set([...s, first.runId]))} />
      </section>
    );
  }
  if (first) return <DockedAsk key={first.id} it={first} count={asks.length} botKey={botKey} botName={botName} provider={provider} />;
  if (asideLatest && now.getTime() - asideLatest.at.getTime() < DONE_SHOWN_MS && (!recentDone || asideLatest.at > recentDone.at)) {
    return (
      <section className="ask-dock" id={ASK_DOCK_ID} tabIndex={-1} aria-label={`${botName}'s ask`} data-state="done">
        <AsideDoneLine a={asideLatest} provider={provider} />
      </section>
    );
  }
  if (recentDone && now.getTime() - recentDone.at.getTime() < DONE_SHOWN_MS) {
    // Not that it waits: the thread says so under the message, and when it no longer does.
    const line = answeredLine(handedOver(recentDone) ?? recentDone);
    return (
      <section className="ask-dock" id={ASK_DOCK_ID} tabIndex={-1} aria-label={`${botName}'s ask`} data-state="done">
        <DoneLine v={{ kind: "done", line, mine: true, at: recentDone.at }} />
      </section>
    );
  }
  return null;
}

function DockedAsk({ it, count, botKey, botName, provider }: { it: Interrupt; count: number } & Omit<DockProps, "interrupts">) {
  const state = useAsk(it.ask, it, provider);
  const local = useLocalAside(it.id);
  const asideKeys = useAsideKeys(it);
  // Folded to one line (DECISIONS 120): kept per ask while the tab is open, and no key answers it.
  const [folded, setFold] = useFolded(it.id);
  const bodyId = useId();
  const ask = it.ask;
  const edits = useDraftEdits(it.id);
  const service = askService(ask);
  const settable = canSetAside(state.view);
  const onKeyDown = (e: KeyboardEvent<HTMLElement>) => {
    if (folded) return;
    if (settable && !asideBusy(local) && asideKeys(e)) return;
    askKeys(state)(e);
  };

  // Digits work from anywhere on the page, outside a text box, like a pending question in a chat app.
  const stateRef = useRef(state);
  stateRef.current = state;
  const foldedRef = useRef(folded);
  foldedRef.current = folded;
  useEffect(() => {
    const onKey = (e: globalThis.KeyboardEvent) => {
      if (e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey || e.repeat || typing(e.target)) return;
      if (foldedRef.current || document.querySelector('[role="dialog"]')) return;
      if (pickByDigit(stateRef.current, e.key)) e.preventDefault();
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);

  const v = state.view;
  if (v.kind === "done") {
    return (
      <section className="ask-dock" id={ASK_DOCK_ID} tabIndex={-1} aria-label={`${botName}'s ask`} data-state="done">
        <DoneLine v={v} />
      </section>
    );
  }
  return (
    <section
      className="ask-dock"
      id={ASK_DOCK_ID}
      tabIndex={-1}
      aria-label={`${botName} asks`}
      data-state={v.kind}
      data-folded={folded || undefined}
      onKeyDown={onKeyDown}
    >
      {/* Fixed slots, so the fold button stays the same element and keeps the focus. */}
      <header className="ask-dock-head">
        <span className="light-slot">
          <LightShape state="needs" />
        </span>
        {folded ? <span className="ask-dock-agent">{botName}</span> : null}
        <p className="ask-dock-prompt">
          <LinkedText text={dockPrompt(ask, it, edits)} />
        </p>
        {service && !folded ? <ToolChip tool={service} /> : null}
        {count > 1 ? <span className="ask-dock-count num">{folded ? `${count} asks wait` : `1 of ${count}`}</span> : null}
        <button
          type="button"
          className="ask-dock-fold"
          aria-expanded={!folded}
          aria-controls={bodyId}
          aria-label="Show the whole ask"
          title={folded ? "Expand" : "Collapse"}
          onClick={() => setFold(!folded)}
        >
          <ChevronGlyph />
        </button>
      </header>
      <div className="ask-dock-body" id={bodyId} hidden={folded}>
        {local && asideBusy(local) ? (
          <AsideStatus a={local} provider={provider} />
        ) : (
          <>
            {local?.phase === "failed" ? <AsideStatus a={local} provider={provider} /> : null}
            <AskBody
              state={state}
              botKey={botKey}
              botName={botName}
              hintExtra={ask?.kind === "choice" ? "A message instead may skip it." : ask?.kind === "connect" ? "Allow is for this request only." : undefined}
              aside={settable ? <AsideButtons it={it} /> : null}
            />
          </>
        )}
      </div>
    </section>
  );
}

/**
 * The dock's question. A draft shows its subject in its card, so the dock
 * asks who it goes to instead: "Send this email to dana@example.com?", as it
 * stands on screen.
 */
export function dockPrompt(ask: Ask | undefined, it: Interrupt, edits?: DraftEdits): string {
  const d = ask?.draft;
  if (d && ask?.kind === "email_draft") {
    const to = d.platform === "email" ? splitAddresses(onScreen(d, edits).to) : d.to;
    const more = to.length > 1 ? ` and ${to.length - 1} more` : "";
    if (to[0]) return `Send this ${d.platform === "email" ? "email" : "draft"} to ${to[0]}${more}?`;
    return "Send this draft?";
  }
  return ask?.prompt || it.title || askWords(ask?.kind ?? "");
}

/** Not now and Dismiss sit beside an ask while it waits for you, not while your answer is on its way. */
export function canSetAside(v: AskView): boolean {
  return v.kind === "choose" || v.kind === "cannot";
}
