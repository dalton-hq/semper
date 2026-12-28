import { Link, createRootRoute, createRoute, createRouter, redirect, type RouterHistory } from "@tanstack/react-router";
import { Shell } from "./routes/Shell";
import { Inbox } from "./routes/inbox";
import { NewChat } from "./routes/new";
import { AgentRoute, ChatRoute, OtherRoute } from "./routes/agent.$botKey";
import { RunRoute } from "./routes/run.$runId";
import { SentRoute } from "./routes/sent.$batchId";
import { GroupRoute } from "./routes/group.$groupId";
import { NewGroup } from "./routes/groups.new";
import { ConnectBot, EditBot, NewBot } from "./routes/bots";
import { SettingsRoute } from "./routes/settings";
import { UpdatesRoute } from "./routes/updates";
import { HistoryRoute } from "./routes/history";
import { Broken } from "./routes/Loading";

function NotFound() {
  return (
    <div className="state-line">
      <p>There is nothing at this address.</p>
      <p>
        <Link to="/">Go to the Inbox</Link>
      </p>
    </div>
  );
}

/** Opens a thread at a run, and at one message of it: a link to a run, or a search hit. */
function atRun(search: Record<string, unknown>): { run?: string; entry?: string } {
  const words = (v: unknown) => (typeof v === "string" && v !== "" && v.length <= 300 ? v : undefined);
  const run = words(search.run);
  const entry = words(search.entry);
  return run ? { run, ...(entry ? { entry } : {}) } : {};
}

const rootRoute = createRootRoute({ component: Shell, notFoundComponent: NotFound });

const routeTree = rootRoute.addChildren([
  createRoute({ getParentRoute: () => rootRoute, path: "/", component: Inbox }),
  // `several`: opens the agent picker, for a quick group (DECISIONS 146).
  createRoute({
    getParentRoute: () => rootRoute,
    path: "/new",
    component: NewChat,
    validateSearch: (search: Record<string, unknown>): { several?: 1 } => (search.several === 1 || search.several === "1" ? { several: 1 } : {}),
  }),
  createRoute({ getParentRoute: () => rootRoute, path: "/agent/$botKey", component: AgentRoute }),
  // One of an agent's chats, and what it did in no chat (DECISIONS 334).
  createRoute({ getParentRoute: () => rootRoute, path: "/agent/$botKey/chat/$chatId", component: ChatRoute, validateSearch: atRun }),
  createRoute({ getParentRoute: () => rootRoute, path: "/agent/$botKey/other", component: OtherRoute, validateSearch: atRun }),
  createRoute({ getParentRoute: () => rootRoute, path: "/run/$runId", component: RunRoute }),
  createRoute({ getParentRoute: () => rootRoute, path: "/sent/$batchId", component: SentRoute }),
  createRoute({ getParentRoute: () => rootRoute, path: "/group/$groupId", component: GroupRoute }),
  createRoute({ getParentRoute: () => rootRoute, path: "/groups/new", component: NewGroup }),
  // A bot of your own (DECISIONS 339), and its settings.
  createRoute({ getParentRoute: () => rootRoute, path: "/bots/new", component: NewBot }),
  // One the person has already, on this computer (DECISIONS 353).
  createRoute({ getParentRoute: () => rootRoute, path: "/bots/connect", component: ConnectBot }),
  createRoute({ getParentRoute: () => rootRoute, path: "/agent/$botKey/edit", component: EditBot }),
  createRoute({ getParentRoute: () => rootRoute, path: "/settings", component: SettingsRoute }),
  // Stop all's review over the Inbox (DECISIONS 204): the desktop app's menu bar opens it.
  createRoute({ getParentRoute: () => rootRoute, path: "/stop", component: Inbox }),
  createRoute({ getParentRoute: () => rootRoute, path: "/history", component: HistoryRoute }),
  createRoute({ getParentRoute: () => rootRoute, path: "/updates", component: UpdatesRoute }),
  // Addresses from before the chat layout (DECISIONS 038) still land somewhere useful.
  createRoute({
    getParentRoute: () => rootRoute,
    path: "/agents/$botKey",
    beforeLoad: ({ params }) => {
      throw redirect({ to: "/agent/$botKey", params: { botKey: params.botKey } });
    },
  }),
  createRoute({
    getParentRoute: () => rootRoute,
    path: "/runs/$runId",
    beforeLoad: ({ params }) => {
      throw redirect({ to: "/run/$runId", params: { runId: params.runId } });
    },
  }),
  createRoute({
    getParentRoute: () => rootRoute,
    path: "/agents",
    beforeLoad: () => {
      throw redirect({ to: "/" });
    },
  }),
  createRoute({
    getParentRoute: () => rootRoute,
    path: "/deadlines",
    beforeLoad: () => {
      throw redirect({ to: "/" });
    },
  }),
]);

export function createAppRouter(history?: RouterHistory) {
  return createRouter({ routeTree, history, defaultErrorComponent: Broken });
}

declare module "@tanstack/react-router" {
  interface Register {
    router: ReturnType<typeof createAppRouter>;
  }
}
