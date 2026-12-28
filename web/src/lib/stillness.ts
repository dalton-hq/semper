// The lights move only in the window you use (DECISIONS 361). Even a 12 px
// ring that pulses makes the browser draw the page at every refresh of the
// screen, 120 times a second, for as long as the window can be seen. So while
// another window has the focus, the page is marked and app.css pauses them. A
// ring that appeared meanwhile pulses when you come back.

/** Follows whether you use this window. Returns a function that stops. */
export function watchStillness(): () => void {
  const root = document.documentElement;
  const update = () => {
    if (document.visibilityState === "visible" && document.hasFocus()) delete root.dataset.away;
    else root.dataset.away = "";
  };
  update();
  document.addEventListener("visibilitychange", update);
  window.addEventListener("focus", update);
  window.addEventListener("blur", update);
  return () => {
    document.removeEventListener("visibilitychange", update);
    window.removeEventListener("focus", update);
    window.removeEventListener("blur", update);
  };
}
