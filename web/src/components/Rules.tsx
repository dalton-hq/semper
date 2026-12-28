// Settings, Rules (DECISIONS 205): every platform's own standing approval
// rules in one place, read only through what each platform documents. Semper
// shows them and never writes one (DECISIONS 008). Where Semper cannot read
// them, one line says where they live, with a link. Grok Bot, Hermes Agent,
// Claude Duet, OpenAI dots, Meta Muse and Rakazo come first; a platform after them
// folds under More platforms while it is not connected (DECISIONS 280).
import { useId, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ConnectError } from "@connectrpc/connect";
import type { PlatformRules, Rule } from "../gen/semper/v1/semper_pb";
import { foldPlatforms } from "../lib/connections";
import { queryKeys, useSemper } from "../lib/data";
import { MoreToggle, foldedId } from "./MorePlatforms";

function ruleWords(r: Rule): string {
  return r.byDefault ? `${r.words} (the default)` : r.words;
}

export function Rules() {
  const { data } = useSemper();
  const rules = useQuery({ queryKey: queryKeys.rules, queryFn: () => data.listRules({}) });
  const listId = useId();
  const [moreOpen, setMoreOpen] = useState(false);
  if (rules.isPending) return <p className="settings-note">Reading each platform's rules.</p>;
  if (rules.isError)
    return (
      <p className="conn-error" role="alert">
        Semper could not read the rules. {rules.error instanceof ConnectError ? rules.error.rawMessage : ""}
      </p>
    );
  const { shown, more } = foldPlatforms(rules.data.platforms, (p) => p.platform, (p) => p.connected);
  return (
    <>
      <p className="settings-note">
        What each platform lets its agents do without asking you. Semper shows these and never changes them: change them in each platform. What
        your own Semper bots may do is under Semper bots.
      </p>
      {[
        ...shown.map((p) => <PlatformRegion key={p.platform} p={p} />),
        more.length > 0 ? (
          <div key="more-platforms" className="settings-group rules-more">
            <MoreToggle count={more.length} open={moreOpen} onToggle={() => setMoreOpen((o) => !o)} controls={more.map((p) => foldedId(listId, p.platform))} />
          </div>
        ) : null,
        ...more.map((p) => <PlatformRegion key={p.platform} p={p} id={foldedId(listId, p.platform)} hidden={!moreOpen} />),
      ]}
    </>
  );
}

/** One platform's rules, or where they live. */
function PlatformRegion({ p, id, hidden = false }: { p: PlatformRules; id?: string; hidden?: boolean }) {
  return (
    <section className="settings-group rules-platform" aria-label={p.name} id={id} hidden={hidden}>
      <h4>
        {p.name}
        {p.connected ? null : <span className="rules-off"> Not connected</span>}
      </h4>
      <p className="settings-note">{p.line}</p>
      {p.agents.map((a) => (
        <div key={a.botKey} className="rules-agent">
          <p className="settings-line rules-agent-name">{a.name}</p>
          {a.rules.length === 0 ? (
            <p className="settings-note">No tools, so no rules.</p>
          ) : (
            <dl className="rules-list">
              {a.rules.map((r, i) => (
                <div key={`${r.what}-${i}`}>
                  <dt>{r.what}</dt>
                  <dd>{ruleWords(r)}</dd>
                </div>
              ))}
            </dl>
          )}
        </div>
      ))}
      {p.connected && p.platform === "claude" && p.agents.length === 0 ? <p className="settings-note">No agents yet.</p> : null}
      {p.openUrl ? (
        <p className="settings-line">
          <a href={p.openUrl} target="_blank" rel="noreferrer">
            {p.openLabel}
          </a>
        </p>
      ) : null}
    </section>
  );
}
