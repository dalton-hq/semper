// Settings, Usage (DESIGN 7.5, DECISIONS 183): every tool Semper uses or talks
// to, exactly how, and how much since Semper started. Every fact comes from the
// daemon's declarations, beside the code that makes each call; every count from
// that code's own counter.
import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import { UsageSection, type GetUsageResponse, type ProviderStatus, type UsageCall, type UsageTool } from "../gen/semper/v1/semper_pb";
import {
  claudeConnection,
  desktopConnection,
  foldPlatforms,
  hermesConnection,
  platformFor,
  platformInUse,
  routinesConnection,
  type ConnectionView,
} from "../lib/connections";
import { relayUsage } from "../lib/connector";
import { useIsDemo, useProviderStatus, useSnapshot, useUsage } from "../lib/data";
import { desktopBridge } from "../lib/desktop";
import type { LightState } from "../lib/lights";
import { useNow } from "../lib/now";
import { toDate } from "../lib/proto";
import { recognizedTools } from "../lib/tools";
import { LICENSES_PATH } from "../lib/version";
import {
  countLine,
  demoLine,
  inboundRows,
  inSection,
  keptRows,
  keychainRows,
  leadLine,
  osLine,
  packagesLine,
  readRows,
  toolName,
} from "../lib/usage";
import { ConnectionLogo } from "./ConnectionLogo";
import { LightShape } from "./Light";
import { MoreToggle, foldedId } from "./MorePlatforms";
import { KindIcon } from "./ToolIcon";

/** Where Usage's links go in Settings. */
export type UsageLink = "connections" | "version";

interface Props {
  /** A tool's id or provider to open and scroll to (from Connections). */
  focus?: string;
  /** Opens another section of Settings. */
  onSection?: (section: UsageLink) => void;
}

/** The light and the word a tool's state shows, as Connections shows a platform's. */
function stateOf(t: UsageTool, status: ProviderStatus | undefined, routines: number, now: Date): ConnectionView | { light: LightState; state: string } {
  switch (t.provider) {
    case "hermes":
      return hermesConnection(status, now);
    case "claude":
      return claudeConnection(status, now);
    case "claude-routines":
      return routinesConnection(status, routines);
    case "claude-desktop":
      return desktopConnection(status, now);
  }
  if (t.relay) return relayUsage(t.relay);
  return t.active ? { light: "ran", state: "On" } : { light: "quiet", state: "Off" };
}

function Part({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="usage-part">
      <h5>{title}</h5>
      {children}
    </div>
  );
}

function CallRow({ c, now, hostShown }: { c: UsageCall; now: Date; hostShown: boolean }) {
  const off = c.off ? c.offWhy || "Off." : undefined;
  let count: string;
  if (c.uncounted) {
    count = "";
  } else {
    count = countLine(c.count, toDate(c.lastAt), now);
  }
  return (
    <li className="usage-call" data-off={off ? true : undefined}>
      <p className="usage-call-head">
        <code>{c.key}</code>
        {hostShown && c.host ? <span className="usage-call-host">{c.host}</span> : null}
      </p>
      <p className="usage-call-what">
        {c.what}
        {c.when ? ` ${c.when}` : ""}
      </p>
      {off ? <p className="usage-call-off">{off}</p> : null}
      {count && !off ? <p className="usage-call-count num">{count}</p> : null}
    </li>
  );
}

function Calls({ calls, now, hostShown }: { calls: readonly UsageCall[]; now: Date; hostShown: boolean }) {
  return (
    <ul className="usage-calls">
      {calls.map((c) => (
        <CallRow key={c.key} c={c} now={now} hostShown={hostShown} />
      ))}
    </ul>
  );
}

function ToolBody({ t, now, os, onSection }: { t: UsageTool; now: Date; os: string; onSection?: (s: UsageLink) => void }) {
  const hostShown = t.hosts.length > 1;
  const platform = platformFor(t.provider);
  const appears = platform?.name ?? t.name;
  const osWords = osLine(t, os);
  return (
    <div className="usage-body">
      {t.connects || t.hosts.length > 0 ? (
        <Part title="How it connects">
          {t.connects ? <p className="usage-line">{t.connects}</p> : null}
          {osWords ? <p className="usage-line">{osWords}</p> : null}
          {t.hosts.length > 0 ? (
            <ul className="usage-rows">
              {t.hosts.map((h) => (
                <li key={h.host}>
                  <code>{h.host}</code> {h.what}
                </li>
              ))}
            </ul>
          ) : null}
          {t.address ? (
            <p className="usage-line">
              In use now: <code>{t.address}</code>
            </p>
          ) : null}
        </Part>
      ) : null}
      {t.signIn ? (
        <Part title="Sign-in">
          <p className="usage-line">{t.signIn}</p>
        </Part>
      ) : null}
      {t.reads.length > 0 ? (
        <Part title="What it reads">
          <Calls calls={t.reads} now={now} hostShown={hostShown} />
        </Part>
      ) : null}
      {t.writes.length > 0 ? (
        <Part title="What it sends">
          {t.writesNote ? <p className="usage-line">{t.writesNote}</p> : null}
          <Calls calls={t.writes} now={now} hostShown={hostShown} />
        </Part>
      ) : null}
      {t.never.length > 0 ? (
        <Part title="What it never calls">
          <ul className="usage-rows">
            {t.never.map((n) => (
              <li key={n.key}>
                <code>{n.key}</code> {n.why}
              </li>
            ))}
          </ul>
        </Part>
      ) : null}
      {t.identity.length > 0 || t.identityNote ? (
        <Part title={t.section === UsageSection.PLATFORM ? `How it appears to ${appears}` : "How it appears"}>
          {t.identity.length > 0 ? (
            <ul className="usage-rows">
              {t.identity.map((h) => (
                <li key={`${h.host} ${h.name}`}>
                  <code>
                    {h.name}: {h.value}
                  </code>
                  {hostShown && h.host ? <span className="usage-call-host">{h.host}</span> : null}
                </li>
              ))}
            </ul>
          ) : null}
          {t.identityNote ? <p className="usage-line">{t.identityNote}</p> : null}
        </Part>
      ) : null}
      {t.inbound.length > 0 ? (
        <Part title="Who calls Semper for it">
          <ul className="usage-rows">
            {t.inbound.map((i) => (
              <li key={i.address}>
                <code>{i.address}</code> {i.who} {i.key}
              </li>
            ))}
          </ul>
        </Part>
      ) : null}
      {t.note ? <p className="usage-line usage-note">{t.note}</p> : null}
      {t.whyOff ? <p className="usage-line usage-note">{t.whyOff}</p> : null}
      {platform && onSection ? (
        <p className="usage-line">
          <button type="button" className="text-action" onClick={() => onSection("connections")}>
            Status in Connections
          </button>
        </p>
      ) : null}
      {t.id === "version-check" && onSection ? (
        <p className="usage-line">
          <button type="button" className="text-action" onClick={() => onSection("version")}>
            Check for new versions in Version
          </button>
        </p>
      ) : null}
    </div>
  );
}

/** Whether Connections opened Usage at this tool. */
function focusedOn(t: UsageTool, focus: string | undefined): boolean {
  return focus !== undefined && (focus === t.id || focus === t.provider);
}

function ToolBlock({ t, status, routines, now, os, focus, onSection, id, hidden = false }: {
  t: UsageTool;
  status: ProviderStatus | undefined;
  routines: number;
  now: Date;
  os: string;
  focus?: string;
  onSection?: (s: UsageLink) => void;
  /** Its id and whether it is hidden, under a closed More platforms (DECISIONS 280). */
  id?: string;
  hidden?: boolean;
}) {
  const ref = useRef<HTMLDetailsElement>(null);
  const focused = focusedOn(t, focus);
  useEffect(() => {
    if (focused && !hidden) ref.current?.scrollIntoView?.({ block: "start" });
  }, [focused, hidden]);
  const view = stateOf(t, status, routines, now);
  const platform = platformFor(t.provider);
  const calls = Number(t.calls);
  return (
    <li className="usage-tool" aria-label={t.name} id={id} hidden={hidden}>
      <details ref={ref} open={focused}>
        <summary>
          {platform ? <ConnectionLogo platform={platform} variant="inline" /> : null}
          <span className="usage-tool-name">{t.name}</span>
          <span className="usage-tool-state">
            <span className="light-slot">
              <LightShape state={view.light} />
            </span>
            {view.state}
          </span>
          {calls > 0 ? <span className="usage-tool-count num">{countLine(t.calls, toDate(t.lastCallAt), now)}</span> : null}
        </summary>
        <ToolBody t={t} now={now} os={os} onSection={onSection} />
      </details>
    </li>
  );
}

function Section({ title, lead, children }: { title: string; lead?: string; children: ReactNode }) {
  const id = useId();
  return (
    <section className="settings-group usage-section" aria-labelledby={id}>
      <h4 id={id}>{title}</h4>
      {lead ? <p className="settings-note usage-lead">{lead}</p> : null}
      {children}
    </section>
  );
}

/**
 * A list of tools. With `fold`, the agent platforms as Connections lists them
 * (DECISIONS 280): Grok Bot, Hermes Agent, Claude Duet, OpenAI dots, Meta Muse
 * and Rakazo first, then each one in use, and the rest under More platforms, which opens by
 * itself when Connections opened Usage at a tool inside it.
 */
function Tools({ tools, u, now, focus, onSection, fold = false }: {
  tools: readonly UsageTool[];
  u: GetUsageResponse;
  now: Date;
  focus?: string;
  onSection?: (s: UsageLink) => void;
  fold?: boolean;
}) {
  const status = useProviderStatus();
  const snap = useSnapshot();
  const listId = useId();
  const [moreOpen, setMoreOpen] = useState(false);
  const routines = (snap.data?.bots ?? []).filter((b) => b.provider === "claude-routines" && !b.gone).length;
  const statusOf = (t: UsageTool) => status.data?.providers.find((p) => p.provider === t.provider);
  const { shown, more } = fold ? foldPlatforms(tools, (t) => t.provider || t.id, (t) => platformInUse(statusOf(t), t.active)) : { shown: tools, more: [] };
  const focusInMore = more.some((t) => focusedOn(t, focus));
  useEffect(() => {
    if (focusInMore) setMoreOpen(true);
  }, [focusInMore]);
  const block = (t: UsageTool, folded: boolean) => (
    <ToolBlock
      key={t.id}
      t={t}
      status={statusOf(t)}
      routines={routines}
      now={now}
      os={u.os}
      focus={focus}
      onSection={onSection}
      id={folded ? foldedId(listId, t.id) : undefined}
      hidden={folded && !moreOpen}
    />
  );
  return (
    <ul className="usage-tools">
      {[
        ...shown.map((t) => block(t, false)),
        more.length > 0 ? (
          <li key="more-platforms" className="usage-more">
            <MoreToggle count={more.length} open={moreOpen} onToggle={() => setMoreOpen((o) => !o)} controls={more.map((t) => foldedId(listId, t.id))} />
          </li>
        ) : null,
        ...more.map((t) => block(t, true)),
      ]}
    </ul>
  );
}

const ASK_TOOLS = ["ask-anthropic", "ask-local"];

/** Settings, Usage. */
export function Usage({ focus, onSection }: Props) {
  const usage = useUsage();
  const inPage = useIsDemo();
  const now = useNow();
  const u = usage.data;
  if (!u) {
    return usage.isError ? (
      <p className="field-error">Semper could not say what it uses just now. Check that Semper is running.</p>
    ) : (
      <p className="settings-note">Reading what Semper uses.</p>
    );
  }
  const here = { desktop: desktopBridge() !== undefined };
  const platforms = inSection(u, UsageSection.PLATFORM, here);
  const own = inSection(u, UsageSection.SEMPER, here).filter((t) => !ASK_TOOLS.includes(t.id) || t.active);
  const askOn = u.tools.some((t) => ASK_TOOLS.includes(t.id) && t.active);
  const computer = u.tools.filter((t) => here.desktop || !t.desktopAppOnly);
  const kept = keptRows(computer);
  const read = readRows(computer);
  const keys = keychainRows(computer);
  const inbound = inboundRows(computer);
  const demo = demoLine(u, inPage);
  const computerNote = u.tools.find((t) => t.section === UsageSection.COMPUTER)?.note;
  return (
    <div className="usage">
      <p className="settings-lead">{leadLine(u)}</p>
      {demo ? <p className="settings-note">{demo}</p> : null}
      {u.lab ? <p className="settings-note">{u.lab}</p> : null}

      <Section title="Agent platforms">
        <Tools tools={platforms} u={u} now={now} focus={focus} onSection={onSection} fold />
      </Section>

      <Section title="Semper's own requests">
        <Tools tools={own} u={u} now={now} focus={focus} onSection={onSection} />
        {askOn ? null : <p className="settings-note">No model is set up for Ask Semper or for bots. Nothing leaves for one.</p>}
      </Section>

      {u.undescribed.length > 0 ? (
        <Section title="Not described yet" lead="Semper made these calls, and nothing on this page describes them yet.">
          <ul className="usage-calls">
            {u.undescribed.map((c) => (
              <li key={`${c.tool} ${c.key}`} className="usage-call">
                <p className="usage-call-head">
                  <code>{c.key}</code>
                  <span className="usage-call-host">{toolName(u, c.tool)}</span>
                </p>
                <p className="usage-call-count num">{countLine(c.count, toDate(c.lastAt), now)}</p>
              </li>
            ))}
          </ul>
        </Section>
      ) : null}

      <Section title="On this computer">
        {keys.length > 0 ? (
          <div className="usage-part">
            <h5>Keychain items</h5>
            <ul className="usage-rows">
              {keys.map((k) => (
                <li key={`${k.tool} ${k.name}`}>
                  <code>{k.name}</code> {k.what} <span className="usage-call-host">{k.tool}</span>
                </li>
              ))}
            </ul>
            <p className="settings-note">By name only. Semper never shows a key or a token.</p>
          </div>
        ) : null}
        {read.length > 0 ? (
          <div className="usage-part">
            <h5>Folders and files Semper reads</h5>
            <ul className="usage-rows">
              {read.map((f) => (
                <li key={`${f.tool} ${f.path}`}>
                  <code>{f.path}</code> {f.what} <span className="usage-call-host">{f.tool}</span>
                </li>
              ))}
            </ul>
          </div>
        ) : null}
        {kept.length > 0 ? (
          <div className="usage-part">
            <h5>What Semper keeps</h5>
            <ul className="usage-rows">
              {kept.map((f) => (
                <li key={f.path}>
                  <code>{f.path}</code> {f.what}
                </li>
              ))}
            </ul>
          </div>
        ) : null}
        {inbound.length > 0 ? (
          <div className="usage-part">
            <h5>Who can reach Semper</h5>
            <ul className="usage-rows">
              {inbound.map((i) => (
                <li key={i.address}>
                  <code>{i.address}</code> {i.who} {i.key}
                </li>
              ))}
            </ul>
          </div>
        ) : null}
        {computerNote ? <p className="settings-note">{computerNote}</p> : null}
      </Section>

      <Section title="Services Semper only recognizes" lead="Semper never contacts these. It names their links.">
        <ul className="usage-services">
          {recognizedTools().map((t) => (
            <li key={t.id}>
              <span className="usage-service-name">
                <KindIcon kind={t.kind} tool={t.id} />
                {t.name}
              </span>
              <span className="usage-service-hosts">
                {t.hosts.map((h) => (
                  <code key={h}>{h}</code>
                ))}
              </span>
            </li>
          ))}
        </ul>
      </Section>

      <Section title="Code from others">
        <p className="settings-line">
          <a href={LICENSES_PATH} target="_blank" rel="noreferrer">
            Open-source licenses
          </a>
        </p>
        {u.code ? (
          <>
            <p className="settings-note num">{u.code.groups.map((g) => packagesLine(g.where, g.count)).join(" ")}</p>
            {u.code.files.length > 0 ? (
              <p className="settings-note">
                Files from others in Semper's own code: {u.code.files.map((f) => `${f.what} (${f.license})`).join(", ")}.
              </p>
            ) : null}
          </>
        ) : null}
      </Section>
    </div>
  );
}
