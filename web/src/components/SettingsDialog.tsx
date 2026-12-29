import { useEffect, useId, useLayoutEffect, useRef, useState, type KeyboardEvent } from "react";
import { isNarrow, type SetupAsk } from "../lib/shell";
import { ConnectError } from "@connectrpc/connect";
import { useRouter } from "@tanstack/react-router";
import { readSuggestCounts, suggestCountWords } from "../lib/suggestCounts";
import { desktopBridge } from "../lib/desktop";
import { useAskModel, useCheckVersion, useSetSiteIcons, useSetVersionCheck, useSiteIcons, useSkillPreview, useVersionStatus } from "../lib/data";
import { Copyable } from "./OfficialSetup";
import { useNow } from "../lib/now";
import { useOpenAtLogin } from "../lib/openAtLogin";
import { HOLD_CHOICES, holdWords, setHold, useHold } from "../lib/hold";
import { setRoutinePause, useRoutinePause } from "../lib/routinePause";
import {
  notifyLine,
  notifyLive,
  readNotifyEnv,
  setNotify,
  showNote,
  TEST_NOTE,
  TEST_NOTE_WAIT_MS,
  testNoteLine,
  testNoteResultLine,
  turnOnNotifications,
  useNotifySetting,
} from "../lib/notifications";
import { ACCENTS, THEME_PREFS, useAccent, useTheme, type ThemePref } from "../lib/theme";
import { useAppUpdate } from "../lib/appUpdate";
import { appUpdateWords, checkLine, checkNote, LICENSES_NOTE, LICENSES_PATH, newerRelease, OWNERS_NOTE, thisVersion } from "../lib/version";
import { AskModelSetup } from "./AskModelSetup";
import { Connections } from "./Connections";
import { Devices } from "./Devices";
import { Mailboxes } from "./Mailboxes";
import { CopyButton } from "./OfficialSetup";
import { OpenAtLogin } from "./OpenAtLogin";
import { Rules } from "./Rules";
import { SemperBotsSettings } from "./SemperBots";
import { Usage } from "./Usage";
import { Dialog } from "./Dialog";

export type Section = "connections" | "bots" | "devices" | "mailboxes" | "usage" | "appearance" | "sending" | "rules" | "ask" | "notifications" | "login" | "receipts" | "version";

const SECTIONS: { id: Section; label: string }[] = [
  { id: "connections", label: "Connections" },
  // The person's own bots and their connectors (DECISIONS 339).
  { id: "bots", label: "Semper bots" },
  { id: "usage", label: "Usage" },
  { id: "appearance", label: "Appearance" },
  { id: "sending", label: "Sending" },
  // Every platform's standing approval rules, read only (DECISIONS 205).
  { id: "rules", label: "Rules" },
  { id: "mailboxes", label: "Mailboxes" },
  { id: "ask", label: "Ask Semper" },
  { id: "notifications", label: "Notifications" },
  // Only in a desktop app that can do it (DECISIONS 327).
  { id: "login", label: "At login" },
  { id: "devices", label: "Devices" },
  { id: "receipts", label: "Run receipts" },
  { id: "version", label: "Version" },
];

/**
 * Ask Semper (DECISIONS 159): whether a model answers in words, where it runs,
 * and what leaves this computer. Off until the person chooses; the demo says
 * why it has none.
 */
function AskSemperSettings() {
  const model = useAskModel();
  const m = model.data;
  if (!m) return model.isError ? <p className="settings-line">Semper could not say where Ask Semper's model runs.</p> : null;
  return (
    <div className="settings-ask">
      <p className="settings-line">
        {m.where === ""
          ? "Off. Ask Semper answers by rules from what it has seen, and nothing leaves this computer."
          : `On: ${m.modelName}${m.where === "anthropic" ? ", with your Anthropic API key." : "."} ${m.sends}`}
      </p>
      {m.available ? <AskModelSetup key={`${m.where}:${m.model}`} model={m} canTurnOff /> : <p className="settings-line">{m.whyNot}</p>}
    </div>
  );
}

const THEME_WORDS: Record<ThemePref, string> = { system: "System", dark: "Dark", light: "Light" };

function Appearance() {
  const [theme, setTheme] = useTheme();
  const [accent, setAccent] = useAccent();
  const current = ACCENTS.find((a) => a.id === accent) ?? ACCENTS[0]!;
  return (
    <>
      <fieldset className="settings-group">
        <legend>Theme</legend>
        <div className="segmented">
          {THEME_PREFS.map((pref) => (
            <label key={pref} className="segment">
              <input type="radio" name="theme" value={pref} checked={theme === pref} onChange={() => setTheme(pref)} />
              <span>{THEME_WORDS[pref]}</span>
            </label>
          ))}
        </div>
        <p className="settings-note">Kept in this browser. System follows your computer's setting.</p>
      </fieldset>
      <fieldset className="settings-group">
        <legend>Accent color</legend>
        <div className="swatches">
          {ACCENTS.map((a) => (
            <label key={a.id} className="swatch" title={a.name}>
              <input type="radio" name="accent" value={a.id} aria-label={a.name} checked={accent === a.id} onChange={() => setAccent(a.id)} />
              <span className="swatch-dot" data-accent={a.id} aria-hidden="true" />
            </label>
          ))}
        </div>
        <p className="settings-note">
          {current.name}. It marks what needs you, focus and the main button. Failed and missed stay red.
        </p>
      </fieldset>
      <SiteIcons />
    </>
  );
}

/**
 * Show site icons on links (DECISIONS 195): a link with no curated mark shows
 * the icon its site publishes, which the daemon asks the site for. Off, links
 * show Semper's glyph and the daemon asks no site. Kept in config.toml.
 */
function SiteIcons() {
  const status = useSiteIcons();
  const set = useSetSiteIcons();
  const st = status.data;
  const on = set.isPending ? set.variables : (st?.enabled ?? true);
  const note = st?.whyNot
    ? st.whyNot
    : on
      ? "A link shows its site's own icon. Semper asks the site for it, so the site learns its address was shown here. Kept for every app on this Semper."
      : "Off: links show Semper's glyph, and Semper asks no site for anything.";
  return (
    <fieldset className="settings-group">
      <legend>Show site icons on links</legend>
      <div className="segmented">
        <label className="segment">
          <input type="radio" name="site-icons" value="off" checked={!on} disabled={!st} onChange={() => set.mutate(false)} />
          <span>Off</span>
        </label>
        <label className="segment">
          <input type="radio" name="site-icons" value="on" checked={on} disabled={!st} onChange={() => set.mutate(true)} />
          <span>On</span>
        </label>
      </div>
      <p className="settings-note">{note}</p>
      {set.error ? (
        <p className="field-error" role="alert">
          Semper could not keep this setting: {ConnectError.from(set.error).rawMessage}
        </p>
      ) : null}
    </fieldset>
  );
}

function Sending() {
  const hold = useHold();
  const pause = useRoutinePause();
  return (
    <>
    <fieldset className="settings-group">
      <legend>Undo window before sending</legend>
      <div className="segmented">
        {HOLD_CHOICES.map((ms) => (
          <label key={ms} className="segment">
            <input type="radio" name="hold" value={ms} checked={hold === ms} onChange={() => setHold(ms)} />
            <span>{holdWords(ms)}</span>
          </label>
        ))}
      </div>
      <p className="settings-note">
        {hold === 0 ? "Messages send at once. There is no Undo." : `A message waits ${hold / 1000} s before it goes, with Undo. Kept in this browser.`}
      </p>
    </fieldset>
    <fieldset className="settings-group">
      <legend>Pause and resume routines from Semper</legend>
      <div className="segmented">
        <label className="segment">
          <input type="radio" name="routine-pause" value="off" checked={!pause} onChange={() => setRoutinePause(false)} />
          <span>Off</span>
        </label>
        <label className="segment">
          <input type="radio" name="routine-pause" value="on" checked={pause} onChange={() => setRoutinePause(true)} />
          <span>On</span>
        </label>
      </div>
      <p className="settings-note">
        {pause
          ? "Routines show Pause and Resume in an agent's Details. Each pause or resume still waits for your click and the Undo window. Kept in this browser."
          : "Off: Semper shows routines and Run now, but never pauses or resumes them. Turning a routine off changes what an agent does on its own."}
      </p>
    </fieldset>
    <div className="settings-group">
      <p className="settings-line">Suggested agents</p>
      <p className="settings-note">
        Semper suggests agents by rules, with no model. {suggestCountWords(readSuggestCounts())} A miss is a suggestion you took off, or an agent you
        picked that it did not suggest. Kept in this browser.
      </p>
    </div>
    </>
  );
}

function Notifications() {
  const on = useNotifySetting();
  // The browser's permission changes outside Semper: read it on every render.
  const [, rerender] = useState(0);
  const env = readNotifyEnv();
  const unsupported = !env.desktop && env.permission === "unsupported";
  const [testLine, setTestLine] = useState("");
  const waiting = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const router = useRouter();
  // The desktop app says what macOS did with each note, so the test can tell
  // shown from refused instead of leaving the person to guess.
  useEffect(() => {
    const stop = desktopBridge()?.onNotifyResult?.((r) => {
      if (r.group !== TEST_NOTE.group) return;
      clearTimeout(waiting.current);
      setTestLine(testNoteResultLine(r));
    });
    return () => {
      stop?.();
      clearTimeout(waiting.current);
    };
  }, []);
  const turnOn = () => {
    void turnOnNotifications().then(() => rerender((n) => n + 1));
  };
  // A real notification through the same path as one for an ask, so the
  // person sees what the system shows and whether it is allowed.
  const test = () => {
    clearTimeout(waiting.current);
    showNote(TEST_NOTE, (path) => router.history.push(path));
    if (desktopBridge()?.onNotifyResult) {
      setTestLine("Sending it to macOS.");
      waiting.current = setTimeout(() => setTestLine("macOS did not answer. Check System Settings, Notifications, Semper."), TEST_NOTE_WAIT_MS);
    } else {
      setTestLine(testNoteLine(env));
    }
  };
  return (
    <fieldset className="settings-group">
      <legend>Show a notification when something needs you</legend>
      <div className="segmented">
        <label className="segment">
          <input type="radio" name="notify" value="off" checked={!on || unsupported} disabled={unsupported} onChange={() => setNotify(false)} />
          <span>Off</span>
        </label>
        <label className="segment">
          <input type="radio" name="notify" value="on" checked={on && !unsupported} disabled={unsupported} onChange={turnOn} />
          <span>On</span>
        </label>
      </div>
      <p className="settings-note">{notifyLine(on, env)}</p>
      {notifyLive(on, env) ? (
        <div className="settings-line">
          <button type="button" className="button button-quiet" onClick={test}>
            Send a test notification
          </button>
          <span role="status" className="settings-note">
            {testLine}
          </span>
        </div>
      ) : null}
    </fieldset>
  );
}

/**
 * The Run receipt skill (DESIGN 6.2): its text to save once in the agents' own
 * app, and the line to paste into each agent's instructions.
 */
function Receipts() {
  const pre = useSkillPreview();
  const p = pre.data;
  return (
    <div className="settings-group receipts">
      <p className="settings-note">
        The Run receipt skill teaches every agent to end a run with a short report Semper can read: whether it worked, what it made, and what it needs from you.
      </p>
      {pre.isPending ? (
        <p className="settings-note">Reading the skill.</p>
      ) : !p ? (
        <p className="field-error">Semper could not read the skill just now.</p>
      ) : (
        <>
          <p className="settings-note">Save this skill once in your agents' own app. Semper does not install it for you.</p>
          <CopyButton text={p.markdown} label="Copy the skill" />
          <details className="receipts-skill">
            <summary>The skill</summary>
            <pre>
              <code>{p.markdown}</code>
            </pre>
          </details>
          <p className="settings-note">Then add this line to each agent's instructions:</p>
          <p className="receipts-line">
            <code>{p.instructionLine}</code>
          </p>
        </>
      )}
    </div>
  );
}

/**
 * Which Semper runs, whether a newer one is out, and the switch for the daily
 * check (DECISIONS 157). The daemon asks GitHub; this reads what it knows, and
 * Check now has it ask at once. The desktop app updates itself here (406).
 * The link opens in the browser, from the Mac app too.
 */
function VersionCheck() {
  const status = useVersionStatus(true);
  const setCheck = useSetVersionCheck();
  const check = useCheckVersion();
  const app = useAppUpdate();
  const now = useNow();
  const st = status.data;
  if (status.isPending) return <p className="settings-note">Reading the version.</p>;
  if (!st) return <p className="field-error">Semper could not say its version just now.</p>;
  const newer = newerRelease(st);
  const own = appUpdateWords(st, app.state);
  const line = checkLine(st, now);
  const on = setCheck.isPending ? setCheck.variables : st.checkEnabled;
  return (
    <>
      <div className="settings-group">
        <p className="settings-line num">{thisVersion(st)}</p>
        {newer ? (
          <>
            <p className="settings-line num">
              <span role="status">{own?.line ?? `${newer.line}.`}</span>
              {own?.action ? (
                <button type="button" className="button" onClick={own.action.does === "restart" ? app.restart : app.retry}>
                  {own.action.label}
                </button>
              ) : null}
              <a href={newer.url} target="_blank" rel="noreferrer">
                {own && !own.byHand ? "What is new" : newer.update.link}
              </a>
            </p>
            {newer.name ? <p className="settings-note">{newer.name}</p> : null}
            {own?.note ? <p className="settings-note">{own.note}</p> : null}
            {newer.update.command && (own?.byHand ?? true) ? (
              <>
                <p className="settings-note">{newer.update.line}</p>
                <Copyable text={newer.update.command} />
              </>
            ) : null}
          </>
        ) : line ? (
          <p className="settings-note num">
            {check.isPending ? "Asking GitHub." : line}{" "}
            {st.whyNot ? null : (
              <button type="button" className="text-action" disabled={check.isPending} onClick={() => check.mutate()}>
                Check now
              </button>
            )}
          </p>
        ) : null}
        {check.error && !newer ? (
          <p className="field-error" role="alert">
            {ConnectError.from(check.error).rawMessage}
          </p>
        ) : null}
      </div>
      <fieldset className="settings-group">
        <legend>Check for new versions</legend>
        <div className="segmented">
          <label className="segment">
            <input type="radio" name="version-check" value="off" checked={!on} onChange={() => setCheck.mutate(false)} />
            <span>Off</span>
          </label>
          <label className="segment">
            <input type="radio" name="version-check" value="on" checked={on} onChange={() => setCheck.mutate(true)} />
            <span>On</span>
          </label>
        </div>
        <p className="settings-note">{checkNote(on, !!app.state)}</p>
        {setCheck.error ? (
          <p className="field-error" role="alert">
            Semper could not keep this setting: {ConnectError.from(setCheck.error).rawMessage}
          </p>
        ) : null}
      </fieldset>
    </>
  );
}

/**
 * The Version section: the version and its check, then the open-source
 * licenses (DECISIONS 161), which the daemon serves whatever the check says,
 * and whose the names and logos in the app are (DECISIONS 394).
 * Like the releases page, the link opens in the browser, from the apps too.
 */
function Version() {
  return (
    <>
      <VersionCheck />
      <div className="settings-group">
        <p className="settings-line">
          <a href={LICENSES_PATH} target="_blank" rel="noreferrer">
            Open-source licenses
          </a>
        </p>
        <p className="settings-note">{LICENSES_NOTE}</p>
        <p className="settings-note">{OWNERS_NOTE}</p>
      </div>
    </>
  );
}

/** A section by its id, for Settings opened at one; Connections for anything else. */
export function settingsSection(id: string | undefined): Section {
  return SECTIONS.find((s) => s.id === id)?.id ?? "connections";
}

/** Settings (DESIGN 7.5): a window over the current screen, its sections on the left, or across the top on a narrow screen. */
export function SettingsDialog({
  onClose,
  initial = "connections",
  setup,
}: {
  onClose: () => void;
  /** The section it opens at. */ initial?: Section;
  /** A connector platform whose setup sheet Connections opens with: a card that says its address changed asks for it (DECISIONS 287). */
  setup?: SetupAsk;
}) {
  const [section, setSection] = useState<Section>(initial);
  const login = useOpenAtLogin();
  const now = useNow(60_000);
  const sections = login.state ? SECTIONS : SECTIONS.filter((s) => s.id !== "login");
  // The tool Usage opens at, from a connected row's "What Semper calls".
  const [usageFocus, setUsageFocus] = useState<string | undefined>();
  const openUsage = (provider: string) => {
    setUsageFocus(provider);
    setSection("usage");
  };
  const selected = Math.max(0, sections.findIndex((s) => s.id === section));
  const current = sections[selected]!;
  const [narrow, setNarrow] = useState(isNarrow);
  const titleId = useId();
  const base = useId();
  const tabs = useRef<(HTMLButtonElement | null)[]>([]);

  // Resizing can hide the selected tab even without crossing the breakpoint.
  useLayoutEffect(() => {
    const reveal = () => {
      setNarrow(isNarrow());
      tabs.current[selected]?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
    };
    reveal();
    window.addEventListener("resize", reveal);
    return () => window.removeEventListener("resize", reveal);
  }, [selected]);

  const onTabKey = (e: KeyboardEvent<HTMLButtonElement>, i: number) => {
    let next: number;
    if (e.key === "Home") next = 0;
    else if (e.key === "End") next = sections.length - 1;
    else if (e.key === "ArrowDown" || e.key === "ArrowRight") next = (i + 1) % sections.length;
    else if (e.key === "ArrowUp" || e.key === "ArrowLeft") next = (i + sections.length - 1) % sections.length;
    else return;
    e.preventDefault();
    const s = sections[next];
    if (!s) return;
    setSection(s.id);
    tabs.current[next]?.focus();
  };

  return (
    <Dialog labelledBy={titleId} onClose={onClose} className="settings">
      <header className="settings-head">
        <h2 id={titleId}>Settings</h2>
        <button type="button" className="button button-quiet" onClick={onClose}>
          Close
        </button>
      </header>
      <div className="settings-body">
        <div className="settings-nav" role="tablist" aria-label="Sections" aria-orientation={narrow ? "horizontal" : "vertical"}>
          {sections.map((s, i) => (
            <button
              key={s.id}
              ref={(el) => {
                tabs.current[i] = el;
              }}
              type="button"
              role="tab"
              id={`${base}-tab-${s.id}`}
              aria-selected={s.id === current.id}
              aria-controls={`${base}-panel`}
              tabIndex={s.id === current.id ? 0 : -1}
              data-autofocus={s.id === current.id ? true : undefined}
              className="settings-tab"
              onClick={() => {
                setSection(s.id);
                setUsageFocus(undefined);
              }}
              onKeyDown={(e) => onTabKey(e, i)}
            >
              {s.label}
            </button>
          ))}
        </div>
        <div key={current.id} className="settings-panel" role="tabpanel" id={`${base}-panel`} aria-labelledby={`${base}-tab-${current.id}`}>
          <h3>{current.label}</h3>
          {current.id === "connections" ? (
            <Connections onUsage={openUsage} setup={setup} />
          ) : current.id === "bots" ? (
            <SemperBotsSettings now={now} onLeave={onClose} onAsk={() => setSection("ask")} />
          ) : current.id === "devices" ? (
            <Devices />
          ) : current.id === "mailboxes" ? (
            <Mailboxes />
          ) : current.id === "usage" ? (
            <Usage focus={usageFocus} onSection={(s) => setSection(s)} />
          ) : current.id === "appearance" ? (
            <Appearance />
          ) : current.id === "sending" ? (
            <Sending />
          ) : current.id === "rules" ? (
            <Rules />
          ) : current.id === "ask" ? (
            <AskSemperSettings />
          ) : current.id === "notifications" ? (
            <Notifications />
          ) : current.id === "login" ? (
            <OpenAtLogin />
          ) : current.id === "receipts" ? (
            <Receipts />
          ) : (
            <Version />
          )}
        </div>
      </div>
    </Dialog>
  );
}
