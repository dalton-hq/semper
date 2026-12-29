import { Code, ConnectError } from "@connectrpc/connect";
import { Navigate, useParams } from "@tanstack/react-router";
import { ThreadReadError } from "../components/Thread";
import { hasChats } from "../lib/chats";
import { useRun, useSnapshot } from "../lib/data";
import { AgentScreen } from "./agent.$botKey";
import { Loading } from "./Loading";

/**
 * /run/$runId: the agent's thread, opened at that run. The run of an agent
 * with chats opens in its chat, or under Other (DECISIONS 334).
 */
export function RunRoute() {
  const { runId } = useParams({ from: "/run/$runId" });
  const run = useRun(runId);
  const snap = useSnapshot();
  if (run.isPending || snap.isPending) return <Loading />;
  if (!run.data && run.isError && ConnectError.from(run.error).code !== Code.NotFound) {
    return (
      <div className="state-line">
        <ThreadReadError message="Semper could not load this run." retry={run.refetch} />
      </div>
    );
  }
  if (!run.data?.run) {
    return <p className="state-line">Semper does not know this run. It may be older than what Semper keeps.</p>;
  }
  const { botKey, chatId } = run.data.run;
  if (chatId) return <Navigate to="/agent/$botKey/chat/$chatId" params={{ botKey, chatId }} search={{ run: runId }} replace />;
  if (hasChats(snap.data, botKey)) return <Navigate to="/agent/$botKey/other" params={{ botKey }} search={{ run: runId }} replace />;
  return <AgentScreen botKey={botKey} focusRunId={runId} />;
}
