// The line over everything while Semper does not answer this page (DECISIONS 325).
import { useEffect, useState } from "react";
import { SAY_AFTER_MS, aliveWords, useAlive, useAskForRestart, useAskToSignIn, type Where } from "../lib/alive";
import { desktopBridge } from "../lib/desktop";
import { phoneBridge } from "../lib/phone";
import { LightShape } from "./Light";

function whereAmI(): Where {
  return desktopBridge() ? "app" : phoneBridge() ? "phone" : "browser";
}

export function AliveLine({ now }: { now: Date }) {
  const s = useAlive();
  const [said, setSaid] = useState(false);
  const away = s.alive !== "up";
  useEffect(() => {
    if (!away) {
      setSaid(false);
      return;
    }
    const t = setTimeout(() => setSaid(true), SAY_AFTER_MS);
    return () => clearTimeout(t);
  }, [away]);
  useAskForRestart(said && s.alive === "down");
  useAskToSignIn(said && s.alive === "signed_out");
  const words = said ? aliveWords(s, whereAmI(), now) : undefined;
  return (
    // Always there, so a screen reader hears the words when they come.
    <div className="alive-line" role="status" data-shown={words ? "" : undefined}>
      {words ? (
        <>
          <span className="light-slot">
            <LightShape state="failed" />
          </span>
          <strong>{words.title}</strong> <span>{words.line}</span>
        </>
      ) : null}
    </div>
  );
}
