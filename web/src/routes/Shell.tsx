import { useCallback, useEffect, useMemo, useState, type CSSProperties } from "react";
import { Outlet, useNavigate, useRouterState } from "@tanstack/react-router";
import { Verb } from "../gen/semper/v1/semper_pb";
import { AliveLine } from "../components/AliveLine";
import { JumpTo } from "../components/JumpTo";
import { LAUNCHER_ID } from "../components/Launcher";
import { SettingsDialog, settingsSection } from "../components/SettingsDialog";
import { Sidebar } from "../components/Sidebar";
import { StopAllDialog } from "../components/StopAll";
import { SidebarEdge } from "../components/SidebarEdge";
import { connectedOnly } from "../lib/connections";
import {
  useAddressChanges,
  useConnectionRequests,
  useConnectionRequestsFeed,
  useConnectorReach,
  useFavoriteError,
  useIsDemo,
  useProviderStatus,
  useRecentBatches,
  useServerInfo,
  useSetFavorite,
  useSnapshot,
  useVersionStatus,
} from "../lib/data";
import { liveRequests } from "../lib/connectionRequests";
import { sidebarActive } from "../lib/active";
import { sidebarFavorites, type FavoriteTarget } from "../lib/favorites";
import { useLiveUpdates } from "../lib/live";
import { useNotifications } from "../lib/notifications";
import { useNow } from "../lib/now";
import { useActing } from "../lib/acting";
import { useAnswers } from "../lib/answers";
import { useApplySendStatus } from "../lib/sends";
import { ShellProvider, useShell } from "../lib/shell";
import { quickGroups, sidebarGroups } from "../lib/groups";
import { NO_AGENTS, inboxCount, sidebarAgents } from "../lib/sidebar";
import { useTabBadge } from "../lib/tabBadge";
import { useAppUpdate, useFollowNewer } from "../lib/appUpdate";
import { newerRelease, sidebarVersion } from "../lib/version";

/** The layout: the sidebar of agents and one view. */
export function Shell() {
  return (
    <ShellProvider>
      <Layout />
    </ShellProvider>
  );
}

function Layout() {
  const snap = useSnapshot();
  // The provider line follows GetProviderStatus (every 10 s): after a daemon
  // restart the snapshot can hold "not checked yet" until the next full read.
  const providerStatus = useProviderStatus();
  // A newer Semper, as the daemon last heard from GitHub (DECISIONS 157).
  const versionStatus = useVersionStatus();
  // The desktop app fetches it and restarts into it on a click (DECISIONS 406).
  const appUpdate = useAppUpdate();
  useFollowNewer(newerRelease(versionStatus.data) ? versionStatus.data?.newer?.version : undefined, versionStatus.dataUpdatedAt);
  // Lab mode (DECISIONS 235): a scratch Semper says so on every screen.
  const serverInfo = useServerInfo();
  const now = useNow();
  const shell = useShell();
  const demo = useIsDemo();
  const applySend = useApplySendStatus();
  const answers = useAnswers();
  const acting = useActing();
  // An action event is an answer's or a verb's; each store keeps only its own request ids.
  const onAction = useCallback(
    (status: Parameters<typeof answers.applyAction>[0]) => {
      if (status.verb === Verb.ANSWER || status.verb === Verb.UNSPECIFIED) answers.applyAction(status);
      else acting.applyAction(status);
    },
    [answers, acting],
  );
  useLiveUpdates({ onSend: applySend, onAction });
  // Platforms asking to connect (DECISIONS 283): followed here, counted with what needs you.
  useConnectionRequestsFeed();
  const requests = liveRequests(useConnectionRequests(), now);
  // Platforms whose address changed (DECISIONS 287), on the same feed and counted the same way.
  const changes = useAddressChanges();
  const reach = useConnectorReach();
  useNotifications();

  const all = useMemo(() => (snap.data ? sidebarAgents(snap.data) : NO_AGENTS), [snap.data]);
  const allSaved = useMemo(() => (snap.data ? sidebarGroups(snap.data, all) : undefined), [snap.data, all]);
  // Messages sent to several agents this week: the short-lived groups (DECISIONS 146).
  const batches = useRecentBatches();
  const quick = useMemo(
    () => (snap.data && batches.data ? quickGroups(batches.data, all, snap.data.bots, now) : []),
    [snap.data, batches.data, all, now],
  );
  // Starred agents and groups move to Favorites (DECISIONS 114); then whatever
  // works or needs you moves to Active, from wherever it was (DECISIONS 186).
  // Each is listed once.
  const split = useMemo(
    () => (snap.data && allSaved ? sidebarActive(sidebarFavorites(snap.data, all, allSaved)) : { active: [], favorites: [], agents: all, saved: allSaved }),
    [snap.data, all, allSaved],
  );
  const { mutate: setFavorite } = useSetFavorite();
  const starError = useFavoriteError();
  const onStar = useCallback((target: FavoriteTarget, starred: boolean) => setFavorite({ ...target, starred }), [setFavorite]);
  const count = inboxCount(snap.data) + requests.length + changes.length;

  // The title carries the count, so a background tab shows it (PLAN T2.5),
  // and in a browser the favicon gets the needs-you dot (DECISIONS 115).
  useTabBadge(count);

  // A new view closes the drawer.
  const path = useRouterState({ select: (s) => s.location.pathname });
  const { closeDrawer, setJumpOpen, setSettingsOpen } = shell;
  useEffect(() => closeDrawer(), [path, closeDrawer]);

  // Settings is a window over the current view. /settings opens it over the
  // Inbox; closing it there goes to the Inbox, so a reload does not reopen it.
  const navigate = useNavigate();
  const atSettings = path === "/settings";
  const settingsShown = shell.settingsOpen || atSettings;

  const openSettings = useCallback(() => {
    setJumpOpen(false);
    closeDrawer();
    setSettingsOpen(true);
  }, [closeDrawer, setJumpOpen, setSettingsOpen]);
  const closeSettings = useCallback(() => {
    setSettingsOpen(false);
    if (atSettings) void navigate({ to: "/", replace: true });
  }, [atSettings, navigate, setSettingsOpen]);

  // Stop all's review (DECISIONS 204): from the Active heading, ⌘K, or /stop,
  // which the desktop app's menu bar opens. Like /settings, /stop is the Inbox
  // with the window over it, and closing it there goes to the Inbox.
  const [stopAllOpen, setStopAllOpen] = useState(false);
  const atStop = path === "/stop";
  const stopAllShown = stopAllOpen || atStop;
  const openStopAll = useCallback(() => {
    setJumpOpen(false);
    closeDrawer();
    setStopAllOpen(true);
  }, [closeDrawer, setJumpOpen]);
  const closeStopAll = useCallback(() => {
    setStopAllOpen(false);
    if (atStop) void navigate({ to: "/", replace: true });
  }, [atStop, navigate]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.isComposing) return;
      const mod = e.metaKey || e.ctrlKey;
      // A shortcut must not move focus or start a new chat behind a modal.
      const modal = mod && document.querySelector('[aria-modal="true"]');
      if (mod && !e.shiftKey && !e.altKey && e.key.toLowerCase() === "k") {
        e.preventDefault();
        if (!modal) setJumpOpen(true);
      } else if (mod && !e.shiftKey && !e.altKey && e.key === ",") {
        e.preventDefault();
        if (!modal) openSettings();
      } else if (mod && e.shiftKey && !e.altKey && e.key.toLowerCase() === "o") {
        // New chat. Cmd+N belongs to the browser; Shift+Cmd+O is what chat apps use on the web.
        e.preventDefault();
        if (!modal) void navigate({ to: "/new" }).then(() => document.getElementById(LAUNCHER_ID)?.focus());
      } else if (e.key === "Escape") {
        closeDrawer();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [closeDrawer, setJumpOpen, openSettings, navigate]);

  return (
    <div
      className="app"
      data-sidebar={shell.sidebarOpen ? "open" : "closed"}
      data-drawer={shell.drawerOpen ? "open" : "closed"}
      style={{ "--sidebar-width": `${shell.sidebarWidth}px` } as CSSProperties}
    >
      <Sidebar
        active={split.active}
        favorites={split.favorites}
        onStar={onStar}
        starError={starError}
        groups={split.agents}
        saved={split.saved}
        quick={quick}
        inboxCount={count}
        updatesCount={snap.data?.unseenUpdates ?? 0}
        providers={connectedOnly(providerStatus.data?.providers ?? snap.data?.providers ?? [])}
        reach={reach}
        now={now}
        onHide={shell.hideSidebar}
        onNavigate={closeDrawer}
        onJump={() => setJumpOpen(true)}
        onSettings={openSettings}
        onStopAll={openStopAll}
        settingsOpen={settingsShown}
        demo={demo}
        lab={serverInfo.data?.lab}
        newRelease={sidebarVersion(versionStatus.data, appUpdate.state)}
        onUpdate={appUpdate.restart}
      />
      {shell.sidebarOpen ? <SidebarEdge width={shell.sidebarWidth} onWidth={shell.setSidebarWidth} /> : null}
      <div className="sb-backdrop" aria-hidden="true" onClick={closeDrawer} />
      <main className="main">
        <AliveLine now={now} />
        <Outlet />
      </main>
      {shell.jumpOpen ? (
        <JumpTo
          agents={[
            ...split.active.map((a) => a.agent),
            ...split.favorites.flatMap((f) => (f.kind === "agent" ? [f.agent] : [])),
            ...split.agents.chats,
            ...split.agents.agents,
            ...split.agents.hidden,
            ...split.agents.away,
          ]}
          onClose={() => setJumpOpen(false)}
          onSettings={openSettings}
          onStopAll={openStopAll}
        />
      ) : null}
      {settingsShown ? <SettingsDialog onClose={closeSettings} initial={settingsSection(shell.settingsSection)} setup={shell.settingsSetup} /> : null}
      {stopAllShown && !settingsShown ? <StopAllDialog onClose={closeStopAll} /> : null}
    </div>
  );
}
