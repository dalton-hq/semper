// Semper opens by itself when the person logs in (DECISIONS 327).
import { loginLine, useOpenAtLogin } from "../lib/openAtLogin";

/** The switch in Settings. */
export function OpenAtLogin() {
  const { state, changing, set } = useOpenAtLogin();
  if (!state) return null;
  const locked = changing || (!state.on && state.note === "move_first");
  return (
    <fieldset className="settings-group">
      <legend>Open Semper when you log in</legend>
      <div className="segmented">
        <label className="segment">
          <input type="radio" name="open-at-login" value="off" checked={!state.on} disabled={locked} onChange={() => set(false)} />
          <span>Off</span>
        </label>
        <label className="segment">
          <input type="radio" name="open-at-login" value="on" checked={state.on} disabled={locked} onChange={() => set(true)} />
          <span>On</span>
        </label>
      </div>
      <p className={state.note === "refused" ? "field-error" : "settings-note"} role={state.note === "refused" ? "alert" : undefined}>
        {loginLine(state)}
      </p>
    </fieldset>
  );
}

/**
 * In the setup of a platform that calls Semper: when its agents can reach it,
 * and in the desktop app one click so a restart does not cut them off.
 */
export function ReachableWhile() {
  const { state, changing, set } = useOpenAtLogin();
  return (
    <>
      <p className="settings-note">
        Agents reach Semper only while it runs and this computer is awake.{" "}
        {state && !state.on && !state.note ? (
          <button type="button" className="text-action" disabled={changing} onClick={() => set(true)}>
            Open Semper when I log in
          </button>
        ) : null}
        {state?.on && !state.note ? "It opens by itself when you log in." : null}
      </p>
      {state?.note ? <p className="settings-note">{loginLine(state)}</p> : null}
    </>
  );
}
