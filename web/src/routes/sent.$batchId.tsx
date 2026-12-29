import { useMemo, useState, type FormEvent } from "react";
import { ConnectError } from "@connectrpc/connect";
import { Link, useNavigate, useParams } from "@tanstack/react-router";
import { SendState, type Batch, type Bot, type Message, type Run, type SendStatus } from "../gen/semper/v1/semper_pb";
import { AgentMark } from "../components/AgentMark";
import { CiteLayer, UserText } from "../components/Cite";
import { citeAttrs } from "../lib/citeDom";
import { useCitations } from "../lib/citations";
import { LAUNCHER_ID } from "../components/Launcher";
import { LightShape } from "../components/Light";
import { Topbar } from "../components/Topbar";
import { agentLight } from "../lib/agents";
import { findReply, fromServer, readBatches, replyInRun, sendLine, type SentBatch } from "../lib/batch";
import { useBatch, useRun, useRunMessages, useSaveGroup, useSiteIconsOn, useSnapshot, useThreadRuns } from "../lib/data";
import { defaultGroupName, quickName } from "../lib/groups";
import { rememberPicks } from "../lib/launcher";
import { LIGHT_WORDS, type LightState } from "../lib/lights";
import { renderBotText } from "../lib/markdown";
import { useCountdownClock } from "../lib/now";
import { sendWords, type PendingSend } from "../lib/pending";
import { heldLine } from "../lib/official";
import { toMs } from "../lib/proto";
import { allRuns, runLight } from "../lib/runs";
import { useLauncherSends } from "../lib/sends";
import { clock } from "../lib/time";
import { LoadError, Loading } from "./Loading";

/** Runs to look in for your message: the newest few that were active since it was sent. */
const LOOK_IN = 3;
const SKEW_MS = 2 * 60_000;

/** /sent/$batchId */
export function SentRoute() {
  const { batchId } = useParams({ from: "/sent/$batchId" });
  return <SentView batchId={batchId} />;
}

interface CardView {
  light: LightState;
  /** The state next to the name, once the agent has the message. */
  state: string;
  /** What the agent said after your message: its messages, as markdown. */
  replies: readonly Message[];
  /** Under the name when there is no reply yet. */
  line: string;
  alert?: boolean;
}

interface Found {
  run: Run | undefined;
  replies: Message[];
  /** It still waits in Semper: the agent has not picked it up. */
  held?: boolean;
}

/** Where one agent's copy stands: held, sending, refused, delivered, working, answered. */
function cardView(bot: Bot | undefined, idle: LightState, p: PendingSend | undefined, found: Found | undefined, recorded: SendStatus | undefined): CardView {
  if (p?.phase === "holding") return { light: idle, state: "", replies: [], line: "Waiting" };
  if (p?.phase === "sending") return { light: idle, state: "", replies: [], line: "Sending" };
  if (p?.phase === "failed" || (p?.phase === "unknown" && !found?.run)) {
    return { light: "failed", state: "", replies: [], line: sendWords(p), alert: true };
  }
  if (p?.phase === "held" && !found?.run) return { light: idle, state: "", replies: [], line: heldLine(bot?.name ?? "the agent") };
  if (!p && recorded && recorded.state !== SendState.ACCEPTED && !found?.run) {
    const failed = recorded.state === SendState.UNKNOWN || recorded.state === SendState.REJECTED;
    return { light: failed ? "failed" : idle, state: "", replies: [], line: sendLine(recorded), alert: failed };
  }
  if (!found?.run) return { light: idle, state: "", replies: [], line: bot?.gone ? "Removed from its app." : "Sent. Waiting for its answer." };
  if (found.held) return { light: idle, state: "", replies: [], line: heldLine(bot?.name ?? "the agent") };
  const light = runLight(found.run);
  const replies = found.replies;
  return { light, state: LIGHT_WORDS[light], replies, line: replies.length > 0 ? "" : "It has your message and is working on it." };
}

/**
 * Before Semper knew which run a send landed in, the page looked for your
 * text in the newest runs active since you sent it. Kept for messages sent
 * before then, which have no request ids.
 */
function useFoundByText(batch: SentBatch, botKey: string, on: boolean): Found | undefined {
  const runs = useThreadRuns(on ? botKey : "");
  const ids = useMemo(
    () =>
      on
        ? (runs.data?.pages[0]?.runs ?? [])
            .filter((r) => (toMs(r.lastActivityAt) ?? toMs(r.openedAt) ?? 0) >= batch.at - SKEW_MS)
            .slice(0, LOOK_IN)
            .map((r) => r.id)
        : [],
    [on, runs.data, batch.at],
  );
  const withMessages = useRunMessages(ids);
  return on ? findReply(withMessages.filter((r) => r !== undefined), batch.text, new Date(batch.at)) : undefined;
}

function AgentCard({ batch, index, server }: { batch: SentBatch; index: number; server: Batch | undefined }) {
  const botKey = batch.botKeys[index]!;
  const sends = useLauncherSends();
  const snap = useSnapshot();
  const key = batch.keys[index];
  const p = key ? sends.all.find((x) => x.batch === batch.id && x.key === key) : undefined;
  const bot = snap.data?.bots.find((b) => b.botKey === botKey);
  const name = bot?.name ?? botKey.split(":").pop() ?? botKey;
  const lastRun = snap.data ? allRuns(snap.data).find((r) => r.botKey === botKey) : undefined;

  // Your message, once the agent has it: the run it landed in (DECISIONS 034).
  const delivered = p === undefined || p.phase === "sent" || p.phase === "held" || p.phase === "unknown";
  // A retry gets a new request id. After a reload the saved keys may still
  // name the original refusal, so use the agent's last attempt in this batch.
  const recorded = server?.sends.findLast((s) => s.botKey === botKey && (!p || s.clientRequestId === p.clientRequestId));
  const runId = p?.runId || recorded?.runId;
  const landed = useRun(delivered && runId ? runId : undefined);
  const byText = useFoundByText(batch, botKey, delivered && !runId && batch.requests === undefined);
  const found = runId ? (landed.data ? replyInRun(landed.data, batch.text) : undefined) : byText;
  const view = cardView(bot, bot ? agentLight(bot, lastRun) : "quiet", p, found, recorded);
  const siteIcons = useSiteIconsOn();
  const runOf = found?.run?.id ?? "";
  // Words cited from its answer wait in your next message to it (DECISIONS 155).
  const cited = useCitations(botKey).length;

  return (
    <li>
      <article className="sent-card" aria-label={name} data-replied={view.replies.length > 0 ? true : undefined}>
        <header className="sent-card-head">
          <span className="light-slot">
            <LightShape state={view.light} />
          </span>
          {bot ? <AgentMark bot={bot} /> : null}
          <span className="sent-agent-name">{name}</span>
          {view.state ? <span className="sent-card-state">{view.state}</span> : null}
        </header>
        {view.replies.length > 0 ? (
          <div className="sent-card-reply">
            {view.replies.map((m, i) => (
              <div
                key={m.entryId || i}
                className="prose"
                {...citeAttrs(m.entryId && runOf ? { id: `m:${m.entryId}`, key: botKey, runId: runOf } : undefined)}
                dangerouslySetInnerHTML={{ __html: renderBotText(m.text, { siteIcons }) }}
              />
            ))}
          </div>
        ) : (
          <p className="sent-card-line" data-tone={view.alert ? "alert" : undefined} role={view.alert ? "alert" : undefined}>
            {view.line}
          </p>
        )}
        {cited > 0 ? (
          <p className="sent-card-cited" role="status">
            {cited === 1 ? "1 citation waits" : `${cited} citations wait`} in your next message to {name}.
          </p>
        ) : null}
        <footer className="sent-card-foot">
          {p?.phase === "failed" ? (
            <button type="button" className="button" onClick={() => sends.retry(p.key)}>
              Retry
            </button>
          ) : null}
          <Link to="/agent/$botKey" params={{ botKey }} className="text-action" aria-label={`Open ${name}'s thread`}>
            Open thread
          </Link>
        </footer>
      </article>
    </li>
  );
}

/** Save as group: keeps the agents of this message under a name, to message them again. */
function SaveAsGroup({ batch, names }: { batch: SentBatch; names: readonly string[] }) {
  const save = useSaveGroup();
  const [open, setOpen] = useState(false);
  const [name, setName] = useState(() => defaultGroupName(names));
  if (save.data) {
    return (
      <p className="sent-saved">
        Saved.{" "}
        <Link to="/group/$groupId" params={{ groupId: save.data.id }} className="text-action">
          Open {save.data.name}
        </Link>
      </p>
    );
  }
  if (!open) {
    return (
      <button type="button" className="button button-quiet" onClick={() => setOpen(true)}>
        Save as group
      </button>
    );
  }
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (name.trim()) save.mutate({ name: name.trim(), memberBotKeys: batch.botKeys, copiedFrom: `batch:${batch.id}` });
  };
  return (
    <form className="sent-save" onSubmit={onSubmit}>
      <label htmlFor="sent-group-name" className="sr-only">
        Group name
      </label>
      <input id="sent-group-name" className="input" value={name} maxLength={60} autoFocus onChange={(e) => setName(e.target.value)} />
      <button type="submit" className="button" disabled={!name.trim() || save.isPending}>
        Save
      </button>
      <button type="button" className="button button-quiet" onClick={() => setOpen(false)}>
        Cancel
      </button>
      {save.error ? (
        <p className="field-error" role="alert">
          {ConnectError.from(save.error).rawMessage}
        </p>
      ) : null}
    </form>
  );
}

/**
 * One message sent to several agents: the message once, then a card per
 * agent that goes from waiting to sending to its answer, so every answer can
 * be read side by side without opening each thread.
 */
export function SentView({ batchId }: { batchId: string }) {
  const snap = useSnapshot();
  const sends = useLauncherSends();
  const navigate = useNavigate();
  // Semper's own record: the run each send landed in, and the message on another device or after the week this browser keeps.
  const server = useBatch(batchId);
  const local = sends.batches.find((b) => b.id === batchId) ?? readBatches().find((b) => b.id === batchId);
  const batch = local ?? (server.data ? fromServer(server.data) : undefined);
  const holding = sends.all.find((p) => p.batch === batchId && p.phase === "holding");
  const now = useCountdownClock(holding !== undefined);

  if (snap.isPending || (!local && server.isPending)) return <Loading />;
  if (snap.isError) return <LoadError error={snap.error} />;
  if (!batch) {
    return (
      <>
        <Topbar>
          <div className="topbar-name">
            <h1>Message not found</h1>
          </div>
        </Topbar>
        <div className="state-line">
          <p>Semper no longer has this message. It keeps a week of them in this browser.</p>
          <p>
            <Link to="/new">New chat</Link>
          </p>
        </div>
      </>
    );
  }

  const n = batch.botKeys.length;
  const group = batch.groupId ? snap.data?.groups.find((g) => g.id === batch.groupId) : undefined;
  const names = batch.botKeys.map((k) => snap.data?.bots.find((b) => b.botKey === k)?.name ?? k.split(":").pop() ?? k);
  const undo = () => {
    if (!holding) return;
    sends.undo(holding.key);
    // A group's message goes back to the group's page; the rest to New chat, with the agents as they were.
    if (batch.groupId) {
      void navigate({ to: "/group/$groupId", params: { groupId: batch.groupId } }).then(() => document.getElementById("group-composer")?.focus());
      return;
    }
    rememberPicks(batch.botKeys);
    void navigate({ to: "/new" }).then(() => document.getElementById(LAUNCHER_ID)?.focus());
  };

  return (
    <>
      <Topbar
        actions={
          holding ? (
            <>
              <span className="sent-hold num" aria-hidden="true">
                {sendWords(holding, now)}
              </span>
              <span className="sr-only" role="status">
                Sending to {n} agents soon. Undo takes it back from all of them.
              </span>
              <button type="button" className="button" onClick={undo}>
                Undo
              </button>
              <button type="button" className="button button-quiet" onClick={() => sends.sendNow(holding.key)}>
                Send now
              </button>
            </>
          ) : undefined
        }
      >
        <div className="topbar-name">
          <h1>{group ? `Your message to ${group.name}` : `Your message to ${n > 1 ? quickName(names) : `${n} agents`}`}</h1>
        </div>
        <p className="sent-when num">{holding ? "Not sent yet" : `${group || n < 2 ? "Sent" : "Quick group, sent"} ${clock(new Date(batch.at))}`}</p>
      </Topbar>
      <div className="view-scroll">
        <div className="column sent">
          <div className="msg msg-user">
            <div className="bubble">
              <UserText text={batch.text} />
            </div>
          </div>
          <ul className="sent-grid" aria-label="Agents it went to">
            {batch.botKeys.map((k, i) => (
              <AgentCard key={k} batch={batch} index={i} server={server.data ?? undefined} />
            ))}
          </ul>
          {!batch.groupId && n > 1 && !holding ? (
            <>
              <p className="sent-quick">A quick group: it stays under Groups for a week. Save it to keep it.</p>
              <SaveAsGroup batch={batch} names={names} />
            </>
          ) : null}
        </div>
      </div>
      <CiteLayer />
    </>
  );
}
