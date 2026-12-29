// The one data seam. Screens read only through these hooks. The source is the
// generated ConnectRPC client when the daemon serves the page, and the demo
// night (demo/snapshot.ts) in tests and on plain Vite (main.tsx picks).
// lib/live.ts follows WatchEvents and refreshes the queries under the keys below.
import { createContext, useCallback, useContext, useEffect, useMemo, useReducer, useRef, useState, type ReactNode } from "react";
import {
  QueryClient,
  QueryClientContext,
  QueryClientProvider,
  keepPreviousData,
  useInfiniteQuery,
  useMutation,
  useMutationState,
  useQueries,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, type Client } from "@connectrpc/connect";
import type { MessageInitShape } from "@bufbuild/protobuf";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { FavoriteSchema, GetSnapshotResponseSchema, WatchConnectionRequestsResponseSchema, type WatchConnectionRequestsResponse } from "../gen/semper/v1/semper_pb";
import type {
  Attachment,
  AttachmentLimits,
  Chat,
  ConnectMailboxRequestSchema,
  ConnectionRequest,
  ExpiredConnectionRequest,
  ConnectorAddressChange,
  ConnectorReach,
  DutySchema,
  HookDecision,
  HookSchema,
  HookState,
  GetRunResponse,
  GetSnapshotResponse,
  PinNoteRequestSchema,
  SemperBotSchema,
  SemperService,
  SetAskModelRequestSchema,
} from "../gen/semper/v1/semper_pb";
import { idleAsk, modelAskReducer } from "./askModel";
import { oneStream } from "./oneStream";
import { withFavorite, type FavoriteTarget } from "./favorites";
import { versionReadEvery } from "./version";
import { sendStopped } from "./connections";
import { OFFICIAL_PROVIDER } from "./official";
import { lastLook } from "./lastLook";
import { thisClient } from "./desktop";

/** The RPCs the screens use. A subset of the generated client. */
export type SemperData = Pick<
  Client<typeof SemperService>,
  | "getSnapshot"
  | "listRuns"
  | "listChats"
  | "getRun"
  | "sendPrompt"
  | "watchEvents"
  | "setViewing"
  | "getProviderStatus"
  | "retryProvider"
  | "answerAsk"
  | "actOnRoutine"
  | "snoozeInterrupt"
  | "dismissInterrupt"
  | "connectProvider"
  | "disconnectProvider"
  | "listDuties"
  | "upsertDuty"
  | "deleteDuty"
  | "previewDutySchedule"
  | "stopRun"
  | "rateRun"
  | "previewReceiptSkill"
  | "listBatches"
  | "listGroups"
  | "saveGroup"
  | "archiveGroup"
  | "askSemper"
  | "askSemperStream"
  | "getAskModel"
  | "setAskModel"
  | "findLocalModels"
  | "findInstalledAgents"
  | "pinNote"
  | "removeNote"
  | "suggestTargets"
  | "setFavorite"
  | "dismissSuggestion"
  | "setKeepGoing"
  | "uploadAttachment"
  | "listUpdates"
  | "markUpdatesSeen"
  | "listOutputs"
  | "getVersionStatus"
  | "setVersionCheck"
  | "checkVersion"
  | "getSiteIcons"
  | "setSiteIcons"
  | "allowProviderAgain"
  | "getOfficialSetup"
  | "setUpOfficial"
  | "setOfficialAgent"
  | "turnOffOfficial"
  | "getConnectorSetup"
  | "turnOnConnector"
  | "turnOffConnector"
  | "listConnectionRequests"
  | "watchConnectionRequests"
  | "allowConnection"
  | "denyConnection"
  | "dismissAddressChange"
  | "revokeConnectorConnection"
  | "setConnectorDoor"
  | "getCloudflared"
  | "getUsage"
  | "getServerInfo"
  | "searchThread"
  | "getAgentTokens"
  | "previewStopAll"
  | "stopAgents"
  | "answerAsks"
  | "listRules"
  | "listHistory"
  | "listDevices"
  | "revokeDevice"
  | "startPairing"
  | "watchPairing"
  | "confirmPairing"
  | "cancelPairing"
  | "listHooks"
  | "saveHook"
  | "setHookState"
  | "removeHook"
  | "decideHookEvents"
  | "listHookEvents"
  | "listMailboxes"
  | "connectMailbox"
  | "disconnectMailbox"
  | "listSemperBots"
  | "getOwnBotSetup"
  | "saveSemperBot"
  | "archiveSemperBot"
  | "getSemperBotMemory"
  | "setSemperBotMemory"
  | "addBotConnector"
  | "signInBotConnector"
  | "setBotConnector"
  | "removeBotConnector"
>;

export const queryKeys = {
  snapshotAll: ["snapshot"] as const,
  snapshot: (since: Date) => ["snapshot", since.getTime()] as const,
  runsAll: ["runs"] as const,
  runs: (botKey: string) => ["runs", botKey] as const,
  /** The runs of one of its chats (DECISIONS 334), "" for the ones in no chat: under runs(botKey), so what refreshes those refreshes it. */
  runsIn: (botKey: string, chatId: string) => ["runs", botKey, chatId] as const,
  /** An agent's chats, by page. */
  chats: (botKey: string) => ["chats", botKey] as const,
  foundChats: (query: string, limit: number) => ["found-chats", query, limit] as const,
  run: (runId: string) => ["run", runId] as const,
  providers: ["providers"] as const,
  dutyPreview: (schedule: string, timeZone: string) => ["dutyPreview", schedule, timeZone] as const,
  skill: (provider: string) => ["skill", provider] as const,
  batchesAll: ["batches"] as const,
  batch: (batchId: string) => ["batches", "one", batchId] as const,
  groupBatches: (groupId: string) => ["batches", "group", groupId] as const,
  recentBatches: ["batches", "recent"] as const,
  suggest: (text: string) => ["suggest", text] as const,
  /** Where Ask Semper's model runs (DECISIONS 159). */
  askModel: ["askModel"] as const,
  localModels: ["localModels"] as const,
  installedAgents: ["installedAgents"] as const,
  updatesAll: ["updates"] as const,
  updates: (f: UpdatesFilter) => ["updates", f.botKey ?? "", f.provider ?? "", f.toolsOnly ?? false, f.limit ?? 0] as const,
  /** One agent's outputs ("" for every agent's), by search, facet and how many. */
  outputs: (botKey: string, query: string, facet: string, limit: number) => ["outputs", botKey, query, facet, limit] as const,
  /** Every outputs query of one agent ("" for the ones across agents). */
  outputsOf: (botKey: string) => ["outputs", botKey] as const,
  version: ["version"] as const,
  /** Whether links show their site's icon (DECISIONS 195). */
  siteIcons: ["siteIcons"] as const,
  /** Grok Bot's official mode (DECISIONS 175); with Tailscale asked or not. */
  officialAll: ["official"] as const,
  official: (checkTailscale: boolean) => ["official", checkTailscale] as const,
  /** The Semper connector's platforms (DECISIONS 198); with Funnel or the door checked or not. */
  connectorAll: ["connector"] as const,
  connector: (provider: string, checkFunnel: boolean, checkDoor: boolean) => ["connector", provider, checkFunnel, checkDoor] as const,
  /** Platforms asking to connect, waiting for the person's click (DECISIONS 283). */
  connectionRequests: ["connectionRequests"] as const,
  /** Platforms whose address changed while they have a connection (DECISIONS 287). */
  addressChanges: ["addressChanges"] as const,
  ranOut: ["connectionRequestsRanOut"] as const,
  /** Whether each platform that is on can reach Semper now (DECISIONS 301). */
  reach: ["reach"] as const,
  /** Every tool Semper uses, and its counts (DECISIONS 183). */
  usage: ["usage"] as const,
  /** The daemon's version and lab mode (DECISIONS 235): read once. */
  serverInfo: ["serverInfo"] as const,
  /** Words found in one agent's thread (DECISIONS 214). */
  threadSearch: (botKey: string, query: string) => ["threadSearch", botKey, query] as const,
  /** Every search in one agent's thread. */
  threadSearchOf: (botKey: string) => ["threadSearch", botKey] as const,
  /** The tokens an agent's runs reported (DECISIONS 217). */
  agentTokens: (botKey: string) => ["agentTokens", botKey] as const,
  /** Who works now, for Stop all (DECISIONS 204). */
  stopAll: ["stopAll"] as const,
  /** Every platform's standing rules (DECISIONS 205). */
  rules: ["rules"] as const,
  /** What you did, by search, agent and kinds (DECISIONS 207). */
  historyAll: ["history"] as const,
  history: (query: string, botKey: string, kinds: readonly number[]) => ["history", query, botKey, kinds.join(",")] as const,
  /** Hooks (DECISIONS 218): every one, or one agent's. */
  hooksAll: ["hooks"] as const,
  hooks: (botKey: string) => ["hooks", botKey] as const,
  /** One hook's log, newest first. */
  hookEventsAll: ["hookEvents"] as const,
  hookEvents: (hookId: string) => ["hookEvents", hookId] as const,
  /** Connected mailboxes and the presets to connect one. */
  mailboxes: ["mailboxes"] as const,
  /** Semper's own bots, their connectors and where they think (DECISIONS 339). */
  semperBots: ["semperBots"] as const,
  /** What one of Semper's own bots remembers (DECISIONS 380). */
  botMemory: (botId: string) => ["botMemory", botId] as const,
  ownBots: ["ownBots"] as const,
};

/** Which updates to list (ListUpdates): everything, one agent's, or one tool's own. */
export interface UpdatesFilter {
  botKey?: string;
  provider?: string;
  toolsOnly?: boolean;
  limit?: number;
}

/** Runs per page in a thread. */
export const THREAD_PAGE = 10;

interface SemperContextValue {
  data: SemperData;
  since: Date;
  /** True on the demo source: the screens say so. */
  demo: boolean;
}

const SemperContext = createContext<SemperContextValue | null>(null);

/** The data source and the report start. For hooks in lib/ only; screens use the hooks below. */
export function useSemper(): SemperContextValue {
  const v = useContext(SemperContext);
  if (!v) throw new Error("useSemper must be used inside SemperProvider");
  return v;
}

export function newQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: { staleTime: 30_000, refetchOnWindowFocus: false, retry: 1 },
    },
  });
}

interface ProviderProps {
  data: SemperData;
  /** Start of the report: the last time this browser looked. */
  since: Date;
  queryClient?: QueryClient;
  demo?: boolean;
  children: ReactNode;
}

export function SemperProvider({ data, since, queryClient, demo = false, children }: ProviderProps) {
  const client = useMemo(() => queryClient ?? newQueryClient(), [queryClient]);
  const value = useMemo(() => ({ data, since, demo }), [data, since, demo]);
  return (
    <QueryClientProvider client={client}>
      <SemperContext.Provider value={value}>{children}</SemperContext.Provider>
    </QueryClientProvider>
  );
}

/**
 * What keeps a file a person attaches (UploadAttachment, DECISIONS 133): local
 * only. Outside the data source (a composer on its own in a test) nothing keeps
 * files, and attaching says so.
 */
export function useKeepFile(): (req: { name: string; mimeType: string; data: Uint8Array }) => Promise<Attachment> {
  const ctx = useContext(SemperContext);
  return useCallback(
    async (req) => {
      if (!ctx) throw new Error("This Semper cannot keep files.");
      const res = await ctx.data.uploadAttachment(req);
      if (!res.attachment) throw new Error("Semper did not keep the file.");
      return res.attachment;
    },
    [ctx],
  );
}

// A client for the provider hooks outside the app's provider: its query never runs.
const spareClient = new QueryClient();
const noSnapshot = { queryKey: ["snapshot", "none"] as const, queryFn: () => Promise.resolve(create(GetSnapshotResponseSchema)), enabled: false };

/**
 * What a provider's agents take with a message, from the snapshot
 * (ProviderStatus.attachments, DECISIONS 133). Outside the data source:
 * nothing known, so text only.
 */
export function useAttachLimits(): (provider: string) => AttachmentLimits | undefined {
  const providers = useProviderStatuses();
  return useCallback((p: string) => providers?.find((x) => x.provider === p)?.attachments, [providers]);
}

/** How often Semper asks what a provider takes while it refuses a file. */
const LIMITS_AGAIN = 5_000;

/**
 * Asks again what the providers take while a file is refused (DECISIONS 393):
 * a model server that was off is back, or the person picked another model, and
 * the file is still in the box.
 */
export function useLimitsAgain(refused: boolean): void {
  const client = useContext(QueryClientContext);
  useEffect(() => {
    if (!refused || !client) return;
    const timer = setInterval(() => {
      if (document.visibilityState === "visible") void client.invalidateQueries({ queryKey: queryKeys.snapshotAll });
    }, LIMITS_AGAIN);
    return () => clearInterval(timer);
  }, [refused, client]);
}

/**
 * Whether a provider links a reply to the message it answers
 * (ProviderStatus.replies, DECISIONS 193). Unknown: no, so Semper quotes it.
 */
export function useLinksReplies(): (provider: string) => boolean {
  const providers = useProviderStatuses();
  return useCallback((p: string) => providers?.find((x) => x.provider === p)?.replies ?? false, [providers]);
}

/** The snapshot's providers; outside the data source, none. */
function useProviderStatuses() {
  const ctx = useContext(SemperContext);
  const client = useContext(QueryClientContext);
  const snap = useQuery<GetSnapshotResponse>(ctx ? snapshotQuery(ctx.data, ctx.since) : noSnapshot, client ?? spareClient);
  return snap.data?.providers;
}

/**
 * Why a message to a provider's agents cannot go now (DECISIONS 180, 181),
 * from the snapshot: the provider refused Semper's sends, or every call is
 * stopped. Undefined when it can.
 */
export function useSendStopped(): (provider: string) => string | undefined {
  const ctx = useContext(SemperContext);
  const client = useContext(QueryClientContext);
  const snap = useQuery<GetSnapshotResponse>(ctx ? snapshotQuery(ctx.data, ctx.since) : noSnapshot, client ?? spareClient);
  const providers = snap.data?.providers;
  return useCallback((p: string) => sendStopped(providers?.find((x) => x.provider === p)), [providers]);
}

/** True when the screens show the demo source. */
export function useIsDemo(): boolean {
  return useSemper().demo;
}

/** The snapshot query, for hooks that fetch it outside a component's render. */
export function snapshotQuery(data: SemperData, since: Date) {
  return {
    queryKey: queryKeys.snapshot(since),
    queryFn: ({ signal }: { signal: AbortSignal }) => data.getSnapshot({ since: timestampFromDate(since) }, { signal }),
  };
}

/** Everything the Inbox, the sidebar and the thread header need (GetSnapshot). */
export function useSnapshot() {
  const { data, since } = useSemper();
  return useQuery(snapshotQuery(data, since));
}

/**
 * An agent's runs, newest first, a page at a time (ListRuns): every one, or
 * one chat's, "" for the runs in no chat (DECISIONS 334). Older pages load
 * with fetchNextPage.
 */
export function useThreadRuns(botKey: string, chatId?: string) {
  const { data } = useSemper();
  return useInfiniteQuery({
    queryKey: chatId === undefined ? queryKeys.runs(botKey) : queryKeys.runsIn(botKey, chatId),
    queryFn: ({ pageParam, signal }) => data.listRuns({ botKey, beforeRunId: pageParam, limit: THREAD_PAGE, chatId }, { signal }),
    initialPageParam: "",
    getNextPageParam: (last) => last.nextBeforeRunId || undefined,
    enabled: botKey !== "",
  });
}

/** An agent's chats, newest activity first, a page at a time (ListChats, DECISIONS 334), and whether some runs are in none. */
export function useAgentChats(botKey: string, enabled = true) {
  const { data } = useSemper();
  return useInfiniteQuery({
    queryKey: queryKeys.chats(botKey),
    queryFn: ({ pageParam, signal }) => data.listChats({ botKey, beforeChatId: pageParam }, { signal }),
    initialPageParam: "",
    getNextPageParam: (last) => last.nextBeforeChatId || undefined,
    enabled: enabled && botKey !== "",
  });
}

/**
 * One of an agent's chats: from the snapshot, else from the pages of its
 * chats, read until it is there. `missing`: Semper has no such chat.
 */
export function useChat(botKey: string, chatId: string | undefined): { chat?: Chat; missing: boolean } {
  const snap = useSnapshot();
  const recent = chatId ? snap.data?.chats.find((c) => c.botKey === botKey && c.id === chatId) : undefined;
  const look = chatId !== undefined && chatId !== "" && snap.data !== undefined && !recent;
  const pages = useAgentChats(botKey, look);
  const found = recent ?? (look ? pages.data?.pages.flatMap((p) => p.chats).find((c) => c.id === chatId) : undefined);
  const { hasNextPage, isFetchingNextPage, fetchNextPage } = pages;
  useEffect(() => {
    if (look && !found && hasNextPage && !isFetchingNextPage) void fetchNextPage();
  }, [look, found, hasNextPage, isFetchingNextPage, fetchNextPage]);
  return { chat: found, missing: look && !found && (pages.isError || (pages.data !== undefined && !hasNextPage)) };
}

/** The thread can retry one failed read without reloading the other runs. */
export function useRunReads(runIds: readonly string[]) {
  const { data } = useSemper();
  return useQueries({
    queries: runIds.map((runId) => ({
      queryKey: queryKeys.run(runId),
      queryFn: ({ signal }: { signal: AbortSignal }) => data.getRun({ runId }, { signal }),
    })),
    combine: (results) => results.map((r) => ({ data: r.data, retry: r.isError && !r.isFetching ? r.refetch : undefined })),
  });
}

/** The messages of several runs (GetRun each), in the order given. */
export function useRunMessages(runIds: readonly string[]): (GetRunResponse | undefined)[] {
  const reads = useRunReads(runIds);
  return useMemo(() => reads.map((r) => r.data), [reads]);
}

/** One run with its messages (GetRun). */
export function useRun(runId: string | undefined) {
  const { data } = useSemper();
  return useQuery({
    queryKey: queryKeys.run(runId ?? ""),
    queryFn: ({ signal }) => data.getRun({ runId: runId ?? "" }, { signal }),
    enabled: runId !== undefined && runId !== "",
  });
}

/** One message sent to several agents, as the daemon recorded it, with the run each send landed in (ListBatches). */
export function useBatch(batchId: string) {
  const { data } = useSemper();
  return useQuery({
    queryKey: queryKeys.batch(batchId),
    queryFn: async ({ signal }) => (await data.listBatches({ batchId }, { signal })).batches[0] ?? null,
    enabled: batchId !== "",
  });
}

/** The newest messages sent to several agents at once, for the sidebar's quick groups (ListBatches, DECISIONS 146). */
export function useRecentBatches() {
  const { data } = useSemper();
  return useQuery({
    queryKey: queryKeys.recentBatches,
    queryFn: async ({ signal }) => (await data.listBatches({ limit: 20 }, { signal })).batches,
  });
}

/** A saved group's messages, newest first, each send with its run (ListBatches). */
export function useGroupBatches(groupId: string) {
  const { data } = useSemper();
  return useQuery({
    queryKey: queryKeys.groupBatches(groupId),
    queryFn: async ({ signal }) => (await data.listBatches({ groupId, limit: 20 }, { signal })).batches,
    enabled: groupId !== "",
  });
}

/** A group to save: a new one, or an edit with the version you saw (SaveGroupRequest). */
export interface SaveGroupInit {
  groupId?: string;
  name: string;
  memberBotKeys: string[];
  note?: string;
  copiedFrom?: string;
  baseVersion?: string;
}

/** Saves a group (SaveGroup): a new one, or an edit with the version you saw. The snapshot refreshes. */
export function useSaveGroup() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (req: SaveGroupInit) => (await data.saveGroup(req)).group,
    onSettled: () => queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll }),
  });
}

/** Archives or restores a group (ArchiveGroup). The snapshot refreshes. */
export function useArchiveGroup() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (req: { groupId: string; archived: boolean }) => (await data.archiveGroup(req)).group,
    onSettled: () => queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll }),
  });
}

/**
 * Asks Semper (AskSemper): an answer from its own data, in this browser's
 * time zone, where "overnight" means since this browser last looked
 * (lib/lastLook.ts), or the daemon's 12 h when it does not know. A read:
 * nothing is recorded and no agent is woken. `about`: the agent a thread's
 * /ask is about, when the words name none (DECISIONS 211).
 */
export function useAskSemper(about?: string) {
  const { data } = useSemper();
  return useMutation({
    mutationFn: async (text: string) => {
      const timeZone = Intl.DateTimeFormat().resolvedOptions().timeZone ?? "";
      const looked = lastLook(new Date());
      return (await data.askSemper({ text, lastVisit: looked ? timestampFromDate(looked) : undefined, timeZone, aboutBotKey: about ?? "" })).answer;
    },
  });
}

/** Where Ask Semper's model runs, if anywhere (GetAskModel, DECISIONS 159). Never a key. */
export function useAskModel() {
  const { data } = useSemper();
  return useQuery({ queryKey: queryKeys.askModel, queryFn: async () => (await data.getAskModel({})).model });
}

/**
 * The model servers that answer on this computer (FindLocalModels, DECISIONS
 * 363), asked each time the setup opens: one may have been started since.
 */
export function useLocalModels() {
  const { data } = useSemper();
  return useQuery({ queryKey: queryKeys.localModels, queryFn: async () => (await data.findLocalModels({})).servers, staleTime: 0, gcTime: 0, retry: false });
}

/**
 * The Codex on this computer, and if it is signed in (FindInstalledAgents,
 * DECISIONS 395), asked each time the setup opens. A bot thinks with it: it
 * is no agent in Semper's lists.
 */
export function useInstalledCodex() {
  const { data } = useSemper();
  return useQuery({
    queryKey: queryKeys.installedAgents,
    queryFn: async () => (await data.findInstalledAgents({})).agents.find((a) => a.where === "codex") ?? null,
    staleTime: 0,
    gcTime: 0,
    retry: false,
  });
}

/** A setup to keep (SetAskModelRequest). The key is write only: sent once, never kept here. */
export type SetAskModelInit = MessageInitShape<typeof SetAskModelRequestSchema>;

/** Sets up Ask Semper's model, changes it, or turns it off (SetAskModel). */
export function useSetAskModel() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (req: SetAskModelInit) => (await data.setAskModel(req)).model,
    onSuccess: (model) => {
      queryClient.setQueryData(queryKeys.askModel, model);
      // Semper's own bots think with the same setup (DECISIONS 340).
      void queryClient.invalidateQueries({ queryKey: queryKeys.semperBots });
      // And which files they take goes by it (DECISIONS 382).
      void queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll });
    },
  });
}

/**
 * Asks Semper in words with the model the person set up (AskSemperStream,
 * DECISIONS 159): what the model reads and its answer as it is written come
 * in as they happen, then the answer with its sources, or the rules' answer
 * and why. A read: nothing is recorded and no agent is woken. A new question
 * or reset stops the one before. `about`: the agent a thread's /ask is about (DECISIONS 211).
 */
export function useModelAsk(about?: string) {
  const { data, since } = useSemper();
  const [state, dispatch] = useReducer(modelAskReducer, idleAsk);
  const running = useRef<AbortController | null>(null);
  useEffect(() => () => running.current?.abort(), []);
  const ask = useCallback(
    (text: string) => {
      running.current?.abort();
      const ctl = new AbortController();
      running.current = ctl;
      dispatch({ type: "start", question: text });
      const timeZone = Intl.DateTimeFormat().resolvedOptions().timeZone ?? "";
      void (async () => {
        try {
          for await (const event of data.askSemperStream({ text, lastVisit: timestampFromDate(since), timeZone, aboutBotKey: about ?? "" }, { signal: ctl.signal })) {
            if (ctl.signal.aborted) return;
            dispatch({ type: "event", event });
          }
        } catch (e) {
          if (ctl.signal.aborted) return;
          dispatch({ type: "failed", error: e instanceof ConnectError ? e.rawMessage : e instanceof Error ? e.message : "" });
        }
      })();
    },
    [data, since, about],
  );
  const reset = useCallback(() => {
    running.current?.abort();
    running.current = null;
    dispatch({ type: "reset" });
  }, []);
  return { state, ask, reset };
}

/** A note to pin (PinNoteRequest). */
export type PinNoteInit = MessageInitShape<typeof PinNoteRequestSchema>;

/** Pins a note (PinNote). Nothing is sent: each agent gets it with your next message to it. The snapshot refreshes. */
export function usePinNote() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (req: PinNoteInit) => (await data.pinNote(req)).note,
    onSettled: () => queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll }),
  });
}

/** Removes a note (RemoveNote). The snapshot refreshes. */
export function useRemoveNote() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (noteId: string) => (await data.removeNote({ noteId })).note,
    onSettled: () => queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll }),
  });
}

/** How long the box waits after the last key before it asks for suggestions. */
export const SUGGEST_PAUSE_MS = 200;

/**
 * The agents a request concerns, by rules (SuggestTargets), for text the
 * person stopped typing. A read: nothing is recorded, added or sent.
 */
export function useSuggestTargets(text: string, enabled: boolean) {
  const { data } = useSemper();
  const [settled, setSettled] = useState(text);
  useEffect(() => {
    const t = setTimeout(() => setSettled(text), SUGGEST_PAUSE_MS);
    return () => clearTimeout(t);
  }, [text]);
  const q = settled.trim();
  return useQuery({
    queryKey: queryKeys.suggest(q),
    queryFn: ({ signal }) => data.suggestTargets({ text: q }, { signal }),
    enabled: enabled && q !== "" && settled === text,
    staleTime: 60_000,
  });
}

/** How long a search waits after the last key before it asks. */
export const SEARCH_PAUSE_MS = 150;

/** What is typed, once the keys rest. */
function useSettled(text: string): string {
  const [settled, setSettled] = useState(text);
  useEffect(() => {
    const t = setTimeout(() => setSettled(text), SEARCH_PAUSE_MS);
    return () => clearTimeout(t);
  }, [text]);
  return settled;
}

/**
 * The chats of every agent whose titles hold the words, the best first
 * (ListChats with words, DECISIONS 379), as the words settle. The last answer
 * stays until the next one comes; `looking` says that it is on its way, and
 * `failed` that these words could not be looked up.
 * `letters`: how many the words need. A read: nothing is recorded.
 */
export function useFoundChats(text: string, limit: number, letters: number, enabled = true) {
  const { data } = useSemper();
  const settled = useSettled(text);
  const query = settled.trim();
  const found = useQuery({
    queryKey: queryKeys.foundChats(query, limit),
    queryFn: ({ signal }) => data.listChats({ query, limit }, { signal }),
    enabled: enabled && query.length >= letters,
    placeholderData: keepPreviousData,
    staleTime: 5_000,
  });
  const looking = enabled && (settled !== text || found.isFetching);
  return { chats: found.data?.chats, looking, failed: enabled && !looking && found.isError };
}

/** What an outputs list asks for: one agent's or everyone's, words, a facet, how many. */
export interface OutputsRequest {
  botKey: string;
  query: string;
  facet: string;
  limit: number;
}

/**
 * What agents made and linked (ListOutputs, DECISIONS 152, 153), newest
 * first, searched as the words settle. The last answer stays on screen while
 * the next one comes; `behind` says that it answers other words than those
 * typed now, so nothing in it should open. `letters`: how many the words need;
 * none lists them all.
 * A read: nothing is recorded and no agent is woken.
 */
export function useOutputs(req: OutputsRequest, enabled = true, letters = 0) {
  const { data } = useSemper();
  const settled = useSettled(req.query);
  const query = settled.trim();
  const found = useQuery({
    queryKey: queryKeys.outputs(req.botKey, query, req.facet, req.limit),
    queryFn: ({ signal }) => data.listOutputs({ botKey: req.botKey, query, facet: req.facet, limit: req.limit }, { signal }),
    enabled: enabled && query.length >= letters,
    placeholderData: keepPreviousData,
    staleTime: 30_000,
  });
  return {
    ...found,
    looking: enabled && (settled !== req.query || found.isFetching),
    behind: enabled && (query !== req.query.trim() || found.isPlaceholderData),
  };
}

/** How long the words in a thread's search rest before it looks (DECISIONS 214). */
export const THREAD_SEARCH_PAUSE_MS = 150;

/**
 * Words in one agent's thread (SearchThread, DECISIONS 214): its messages and
 * its runs' reports, newest first. Looks once the words rest; the last
 * answer stays while the next comes. A read: nothing is recorded.
 */
export function useThreadSearch(botKey: string, query: string, enabled = true) {
  const { data } = useSemper();
  const [settled, setSettled] = useState(query);
  useEffect(() => {
    const t = setTimeout(() => setSettled(query), THREAD_SEARCH_PAUSE_MS);
    return () => clearTimeout(t);
  }, [query]);
  const words = settled.trim();
  return useQuery({
    queryKey: queryKeys.threadSearch(botKey, words),
    queryFn: ({ signal }) => data.searchThread({ botKey, query: words }, { signal }),
    enabled: enabled && botKey !== "" && words !== "",
    placeholderData: keepPreviousData,
    staleTime: 10_000,
  });
}

/** The tokens an agent's runs reported over the last 7 and 30 days (GetAgentTokens, DECISIONS 217). */
export function useAgentTokens(botKey: string) {
  const { data } = useSemper();
  return useQuery({
    queryKey: queryKeys.agentTokens(botKey),
    queryFn: ({ signal }) => data.getAgentTokens({ botKey }, { signal }),
    enabled: botKey !== "",
    staleTime: 60_000,
  });
}

/** How often the provider status refreshes while it is on screen: the poller reads about every 15 s. */
const PROVIDERS_EVERY_MS = 10_000;

/** Every provider's health, sign-in source and last read (GetProviderStatus). */
export function useProviderStatus() {
  const { data } = useSemper();
  return useQuery({
    queryKey: queryKeys.providers,
    queryFn: ({ signal }) => data.getProviderStatus({}, { signal }),
    refetchInterval: PROVIDERS_EVERY_MS,
    // Coming back to the window (or waking the laptop) reads it again at once.
    refetchOnWindowFocus: true,
  });
}

/**
 * Which Semper runs and whether a newer one is out (GetVersionStatus, DECISIONS 157).
 * `soon`: read again every few seconds until the daemon heard from GitHub (Settings).
 */
export function useVersionStatus(soon = false) {
  const { data } = useSemper();
  return useQuery({
    queryKey: queryKeys.version,
    queryFn: ({ signal }) => data.getVersionStatus({}, { signal }).then((r) => r.status),
    refetchInterval: (q) => versionReadEvery(q.state.data, soon),
    refetchOnWindowFocus: true,
    staleTime: 60_000,
  });
}

/**
 * Settings, Usage (DECISIONS 183): every tool's declaration and its counts
 * since Semper started, read again every few seconds while the page shows.
 */
/** The daemon's own facts, read once: lab mode's words (DECISIONS 235). */
export function useServerInfo() {
  const { data } = useSemper();
  return useQuery({
    queryKey: queryKeys.serverInfo,
    queryFn: ({ signal }) => data.getServerInfo({}, { signal }),
    staleTime: Infinity,
    refetchOnWindowFocus: false,
  });
}

export function useUsage() {
  const { data } = useSemper();
  return useQuery({
    queryKey: queryKeys.usage,
    queryFn: ({ signal }) => data.getUsage({}, { signal }),
    refetchInterval: 5_000,
  });
}

/** Turns the daily check for a newer Semper on or off (SetVersionCheck). Kept in Semper, not the browser. */
export function useSetVersionCheck() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (enabled: boolean) => data.setVersionCheck({ enabled }).then((r) => r.status),
    onSuccess: (status) => queryClient.setQueryData(queryKeys.version, status),
  });
}

/** Settings' Check now (CheckVersion, DECISIONS 406): the daemon asks GitHub at once. */
export function useCheckVersion() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => data.checkVersion({}).then((r) => r.status),
    onSuccess: (status) => queryClient.setQueryData(queryKeys.version, status),
  });
}

/** Settings' "Show site icons on links" (DECISIONS 195), as the daemon keeps it. */
export function useSiteIcons() {
  const { data } = useSemper();
  return useQuery({
    queryKey: queryKeys.siteIcons,
    queryFn: ({ signal }) => data.getSiteIcons({}, { signal }).then((r) => r.siteIcons),
    staleTime: 60_000,
    refetchOnWindowFocus: true,
  });
}

/**
 * Whether a link may ask the daemon for its site's icon: the switch is on and
 * this Semper fetches. Until the daemon says, no: no icon is asked for while
 * the switch could be off.
 */
export function useSiteIconsOn(): boolean {
  const st = useSiteIcons().data;
  return !!st && st.enabled && st.whyNot === "";
}

/** Turns site icons on or off (SetSiteIcons). Every link redraws its mark. */
export function useSetSiteIcons() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (enabled: boolean) => data.setSiteIcons({ enabled }).then((r) => r.siteIcons),
    onSuccess: (st) => queryClient.setQueryData(queryKeys.siteIcons, st),
  });
}

/**
 * Grok Bot's official mode as Settings shows it (GetOfficialSetup, DECISIONS 175).
 * checkTailscale also asks `tailscale status --json`, which only reads.
 */
export function useOfficialSetup(checkTailscale = false, enabled = true) {
  const { data } = useSemper();
  return useQuery({
    queryKey: queryKeys.official(checkTailscale),
    queryFn: ({ signal }) => data.getOfficialSetup({ checkTailscale }, { signal }).then((r) => r.setup),
    enabled,
    staleTime: 10_000,
  });
}

/** After a change to official mode: its setup, the providers and the agents read again. */
function officialChanged(queryClient: ReturnType<typeof useQueryClient>) {
  void queryClient.invalidateQueries({ queryKey: queryKeys.officialAll });
  void queryClient.invalidateQueries({ queryKey: queryKeys.providers });
  void queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll });
}

/**
 * Turns official mode on (SetUpOfficial). The answer's key shows once, from
 * the mutation's own result: it is never kept in a query.
 */
export function useSetUpOfficial() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (newKey: boolean) => data.setUpOfficial({ newKey }),
    onSettled: () => officialChanged(queryClient),
  });
}

/** What SetOfficialAgent takes. The routine's key is write only. */
export interface OfficialAgentInit {
  key: string;
  shareLink?: string;
  webhookUrl?: string;
  webhookKey?: string;
  removeWebhook?: boolean;
}

/** Sets up one agent's share link and webhook routine (SetOfficialAgent). */
export function useSetOfficialAgent() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (req: OfficialAgentInit) => data.setOfficialAgent(req).then((r) => r.setup),
    onSettled: () => officialChanged(queryClient),
  });
}

/** Stops official mode and forgets the key (TurnOffOfficial). */
export function useTurnOffOfficial() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => data.turnOffOfficial({}).then((r) => r.setup),
    onSettled: () => officialChanged(queryClient),
  });
}

/**
 * One platform of the Semper connector as its setup sheet shows it
 * (GetConnectorSetup, DECISIONS 198). checkFunnel also asks `tailscale funnel
 * status --json`, which only reads; checkDoor calls the connector's own public
 * address once. A new connection shows as soon as its page goes on: the
 * requests' feed reads the setups again after each change (DECISIONS 283).
 * While Semper's tunnel downloads, starts or waits for Cloudflare it reads
 * every 2 s, and while it has an address every 30 s, so a new address shows (282).
 */
export function useConnectorSetup(provider: string, checkFunnel = false, checkDoor = false, enabled = true) {
  const { data } = useSemper();
  return useQuery({
    queryKey: queryKeys.connector(provider, checkFunnel, checkDoor),
    queryFn: ({ signal }) => data.getConnectorSetup({ provider, checkFunnel, checkDoor }, { signal }).then((r) => r.setup),
    enabled,
    staleTime: 10_000,
    refetchInterval: (q) => connectorRefetch(q.state.data),
  });
}

/** The steps of a setup a person is in the middle of: each ends outside the app (DECISIONS 388). */
const UNDER_WAY = ["address", "add", "allow", "checkin", "refused"];

/** How often a connector setup reads again by itself, in ms, or false. */
export function connectorRefetch(setup: { publicDoor: string; tunnel?: { state: string }; stop?: { at: string } } | undefined): number | false {
  const tunnel = setup?.publicDoor === "tunnel" ? setup.tunnel?.state : undefined;
  if (tunnel === "downloading" || tunnel === "starting" || tunnel === "busy" || tunnel === "reconnecting") return 2_000;
  if (setup?.stop && UNDER_WAY.includes(setup.stop.at)) return 5_000;
  if (tunnel === "ready" || tunnel === "changed" || tunnel === "degraded") return 30_000;
  return false;
}

/**
 * Which of these connector platforms are on (DECISIONS 280): the same reads
 * as each row's useConnectorSetup, shared through the cache, so a list can
 * keep a platform that is on out of More platforms.
 */
export function useConnectorsOn(providers: readonly string[]): ReadonlySet<string> {
  const { data } = useSemper();
  const setups = useQueries({
    queries: providers.map((provider) => ({
      queryKey: queryKeys.connector(provider, false, false),
      queryFn: ({ signal }: { signal: AbortSignal }) => data.getConnectorSetup({ provider, checkFunnel: false, checkDoor: false }, { signal }).then((r) => r.setup),
      staleTime: 10_000,
    })),
  });
  return new Set(providers.filter((_, i) => setups[i]?.data?.on));
}

/** After a change to the connector: its setups, the providers and the agents read again. */
function connectorChanged(queryClient: ReturnType<typeof useQueryClient>) {
  void queryClient.invalidateQueries({ queryKey: queryKeys.connectorAll });
  void queryClient.invalidateQueries({ queryKey: queryKeys.providers });
  void queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll });
}

/** Turns a platform on or off (TurnOnConnector, TurnOffConnector). Off revokes its connections. */
export function useSwitchConnector() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (req: { provider: string; on: boolean }) =>
      (req.on ? data.turnOnConnector({ provider: req.provider }) : data.turnOffConnector({ provider: req.provider })).then((r) => r.setup),
    onSettled: () => connectorChanged(queryClient),
  });
}

/**
 * Picks the public door for every platform: the Semper relay, the person's own
 * Funnel (SetConnectorDoor, DECISIONS 228), the person's own address, as
 * they pasted it (281), or Semper's own Cloudflare tunnel (282). The daemon
 * checks the address and writes it one way; another door stops the tunnel.
 */
export function useSetConnectorDoor() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (req: { provider: string; door: "relay" | "funnel" | "address" | "tunnel"; address?: string }) =>
      data.setConnectorDoor({ provider: req.provider, door: req.door, address: req.address ?? "" }).then((r) => r.setup),
    onSettled: () => connectorChanged(queryClient),
  });
}

/**
 * Downloads the pinned cloudflared for Semper's tunnel (GetCloudflared,
 * DECISIONS 282): the daemon checks it against its pinned SHA-256, then
 * starts the tunnel. It returns at once; the setup shows the download.
 */
export function useGetCloudflared() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (provider: string) => data.getCloudflared({ provider }).then((r) => r.setup),
    onSettled: () => connectorChanged(queryClient),
  });
}

const NO_REQUESTS: readonly ConnectionRequest[] = [];

/**
 * The platforms asking to connect (ListConnectionRequests, DECISIONS 283),
 * kept fresh by useConnectionRequestsFeed in the shell. Only this computer's
 * door lists them: elsewhere, and while the list cannot be read, none.
 */
export function useConnectionRequests(): readonly ConnectionRequest[] {
  const { data } = useSemper();
  const q = useQuery({
    queryKey: queryKeys.connectionRequests,
    queryFn: ({ signal }) => data.listConnectionRequests({}, { signal }).then((r) => r.requests),
    staleTime: Infinity,
    retry: false,
  });
  return q.data ?? NO_REQUESTS;
}

const NO_CHANGES: readonly ConnectorAddressChange[] = [];

/**
 * The platforms whose address changed while they have a connection
 * (DECISIONS 287): one card each, sent with the requests to connect and kept
 * fresh by the same feed. Only this computer's door lists them.
 */
export function useAddressChanges(): readonly ConnectorAddressChange[] {
  const { data } = useSemper();
  const q = useQuery({
    queryKey: queryKeys.addressChanges,
    queryFn: ({ signal }) => data.listConnectionRequests({}, { signal }).then((r) => r.addressChanges),
    staleTime: Infinity,
    retry: false,
  });
  return q.data ?? NO_CHANGES;
}

const NO_RAN_OUT: readonly ExpiredConnectionRequest[] = [];

/**
 * The platforms whose last request to connect ran out before the person
 * allowed it (DECISIONS 330), sent with the requests and kept fresh by the
 * same feed. Only this computer's door lists them.
 */
export function useRanOutRequests(): readonly ExpiredConnectionRequest[] {
  const { data } = useSemper();
  const q = useQuery({
    queryKey: queryKeys.ranOut,
    queryFn: ({ signal }) => data.listConnectionRequests({}, { signal }).then((r) => r.expired),
    staleTime: Infinity,
    retry: false,
  });
  return q.data ?? NO_RAN_OUT;
}

const NO_REACH: readonly ConnectorReach[] = [];
const noReach = { queryKey: ["reach", "none"] as const, queryFn: () => Promise.resolve(NO_REACH), enabled: false };

/**
 * Whether each platform that is on can reach Semper now (DECISIONS 301),
 * sent with the requests to connect and kept fresh by the same feed. What
 * Semper knows, never more: a past call is a time, not a connection. Only
 * this computer's door lists it. Outside the data source (a composer on its
 * own in a test): nothing known, so nothing said.
 */
export function useConnectorReach(): readonly ConnectorReach[] {
  const ctx = useContext(SemperContext);
  const client = useContext(QueryClientContext);
  const q = useQuery<readonly ConnectorReach[]>(
    ctx
      ? {
          queryKey: queryKeys.reach,
          queryFn: ({ signal }) => ctx.data.listConnectionRequests({}, { signal }).then((r) => r.reach),
          staleTime: Infinity,
          retry: false,
        }
      : noReach,
    client ?? spareClient,
  );
  return q.data ?? NO_REACH;
}

/** The person's click on Dismiss on a card that says a platform's address changed: that card goes, for that change. */
export function useDismissAddressChange() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (a: Pick<ConnectorAddressChange, "provider" | "id">) => data.dismissAddressChange({ provider: a.provider, id: a.id }),
    onSuccess: (_res, a) =>
      queryClient.setQueryData<readonly ConnectorAddressChange[]>(queryKeys.addressChanges, (list) => (list ?? []).filter((x) => x.id !== a.id)),
    onSettled: () => void queryClient.invalidateQueries({ queryKey: queryKeys.addressChanges }),
  });
}

/** How long the feed waits before it listens again after a drop. */
const FEED_AGAIN_MS = 3_000;

/** Waits, or until the signal ends. */
const pause = (ms: number, signal: AbortSignal) =>
  new Promise<void>((done) => {
    const timer = setTimeout(end, ms);
    function end() {
      clearTimeout(timer);
      signal.removeEventListener("abort", end);
      done();
    }
    signal.addEventListener("abort", end);
  });

/**
 * Follows WatchConnectionRequests while the app runs, one tab for all of the
 * browser's (oneStream): each list of requests
 * and of address changes (DECISIONS 287) replaces the cache, and the
 * connector's setups read again, since a page that went on made a connection. Runs once, in the shell. A door that refuses it (a phone's),
 * or a Semper that runs no connector (Unavailable), is not asked again; a
 * dropped stream, as when the daemon restarts, is.
 */
export function useConnectionRequestsFeed(): void {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  useEffect(
    () =>
      oneStream<WatchConnectionRequestsResponse>({
        name: "semper.requests.v1",
        pack: (m) => toBinary(WatchConnectionRequestsResponseSchema, m),
        unpack: (b) => fromBinary(WatchConnectionRequestsResponseSchema, b),
        take: (m) => {
          queryClient.setQueryData(queryKeys.connectionRequests, m.requests);
          queryClient.setQueryData(queryKeys.addressChanges, m.addressChanges);
          queryClient.setQueryData(queryKeys.reach, m.reach);
          queryClient.setQueryData(queryKeys.ranOut, m.expired);
          void queryClient.invalidateQueries({ queryKey: queryKeys.connectorAll });
        },
        follow: async (signal, say) => {
          while (!signal.aborted) {
            try {
              for await (const m of data.watchConnectionRequests({}, { signal })) if (!m.heartbeat) say(m);
            } catch (e) {
              const code = e instanceof ConnectError ? e.code : undefined;
              if (signal.aborted || code === Code.PermissionDenied || code === Code.Unimplemented || code === Code.Unavailable) return;
            }
            if (!signal.aborted) await pause(FEED_AGAIN_MS, signal);
          }
        },
      }),
    [data, queryClient],
  );
}

/** After the person's click on a request: the list and the connector read again. */
function requestSettled(queryClient: ReturnType<typeof useQueryClient>) {
  void queryClient.invalidateQueries({ queryKey: queryKeys.connectionRequests });
  void queryClient.invalidateQueries({ queryKey: queryKeys.ranOut });
  connectorChanged(queryClient);
}

/** The person's click on Allow, with the word they picked (AllowConnection). Never automatic. */
export function useAllowConnection() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (r: { provider: string; word: string }) => data.allowConnection({ provider: r.provider, match: r.word }),
    onSettled: () => requestSettled(queryClient),
  });
}

/** The person's click on Deny (DenyConnection): Semper's page says it was not allowed. */
export function useDenyConnection() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (provider: string) => data.denyConnection({ provider }),
    onSettled: () => requestSettled(queryClient),
  });
}

/** Revokes one connection, or every one of a platform's when connectionId is empty. */
export function useRevokeConnection() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (req: { provider: string; connectionId?: string }) =>
      data.revokeConnectorConnection({ provider: req.provider, connectionId: req.connectionId ?? "" }).then((r) => r.setup),
    onSettled: () => connectorChanged(queryClient),
  });
}

/** What ConnectProvider takes: a key, and an address or a name for some providers. */
export interface ConnectRequest {
  provider: string;
  baseUrl?: string;
  apiKey?: string;
  name?: string;
  environmentId?: string;
  workspaceId?: string;
}

/**
 * Connects a provider (ConnectProvider). The key is write only.
 */
export function useConnectProvider() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (req: ConnectRequest) => data.connectProvider(req),
    onSettled: () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.providers });
      void queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll });
    },
  });
}

/** Stops reading a connected provider and forgets its key, or removes one Claude Code routine (DisconnectProvider). */
export function useDisconnectProvider() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (req: string | { provider: string; botId: string }) => data.disconnectProvider(typeof req === "string" ? { provider: req } : req),
    onSettled: () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.providers });
      void queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll });
    },
  });
}

/**
 * Turns a kind of call the provider refused back on, after the person read why
 * (AllowProviderAgain, DECISIONS 180). Only the same route is tried again.
 */
export function useAllowProviderAgain() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (req: { provider: string; scope: string }) => data.allowProviderAgain(req),
    onSettled: () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.providers });
      void queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll });
    },
  });
}

/** Asks a provider's poller to try again now, for example after signing in again (RetryProvider). */
export function useRetryProvider() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (provider: string) => data.retryProvider({ provider }),
    onSettled: () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.providers });
      void queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll });
    },
  });
}

/**
 * The next 5 due times of a schedule in a zone, and the schedule in words
 * (PreviewDutySchedule). A schedule that cannot work answers with its reason
 * in `error`. The last answer stays while the next one loads.
 */
export function useDutyPreview(schedule: string, timeZone: string) {
  const { data } = useSemper();
  return useQuery({
    queryKey: queryKeys.dutyPreview(schedule, timeZone),
    queryFn: ({ signal }) => data.previewDutySchedule({ schedule, timeZone }, { signal }),
    enabled: schedule.trim() !== "" && timeZone !== "",
    placeholderData: keepPreviousData,
    staleTime: 60_000,
  });
}

export type DutyInit = MessageInitShape<typeof DutySchema>;

/** Saves a deadline (UpsertDuty). createOnly refuses an id that exists. The snapshot refreshes. */
export function useSaveDuty() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ duty, createOnly }: { duty: DutyInit; createOnly: boolean }) => data.upsertDuty({ duty, createOnly }),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll }),
  });
}

/** Deletes a deadline and its record (DeleteDuty). The snapshot refreshes. */
export function useDeleteDuty() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (dutyId: string) => data.deleteDuty({ dutyId }),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll }),
  });
}

/** The Run receipt skill and its instruction line (PreviewReceiptSkill). */
export function useSkillPreview(provider = OFFICIAL_PROVIDER) {
  const { data } = useSemper();
  return useQuery({
    queryKey: queryKeys.skill(provider),
    queryFn: ({ signal }) => data.previewReceiptSkill({ provider }, { signal }),
  });
}

const FAVORITE_MUTATION = ["setFavorite"] as const;

/** A star or an unstar (SetFavoriteRequest). */
export type SetFavoriteInit = FavoriteTarget & { starred: boolean };

/**
 * Stars or unstars an agent or a saved group (SetFavorite, DECISIONS 114).
 * The sidebar moves at once; the snapshot then refreshes from the daemon,
 * which puts it back if the daemon refused.
 */
export function useSetFavorite() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationKey: FAVORITE_MUTATION,
    mutationFn: async (req: SetFavoriteInit) =>
      (await data.setFavorite({ botKey: req.botKey ?? "", groupId: req.groupId ?? "", starred: req.starred })).favorite,
    onMutate: (req) => {
      const f = create(FavoriteSchema, { botKey: req.botKey ?? "", groupId: req.groupId ?? "", starred: req.starred });
      queryClient.setQueriesData<GetSnapshotResponse>({ queryKey: queryKeys.snapshotAll }, (snap) =>
        snap ? create(GetSnapshotResponseSchema, { ...snap, favorites: withFavorite(snap.favorites, f) }) : snap,
      );
    },
    onSettled: () => queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll }),
  });
}

/**
 * Dismisses a suggested task (DismissSuggestion, DECISIONS 260), once its
 * Undo window is over (components/Suggested.tsx). It leaves the snapshot at
 * once; the snapshot then refreshes, which puts it back if the daemon refused.
 */
export function useDismissSuggestion() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationKey: ["dismissSuggestion"],
    mutationFn: async (suggestionId: string) => (await data.dismissSuggestion({ suggestionId, client: thisClient() })).suggestion,
    onMutate: (suggestionId) => {
      queryClient.setQueriesData<GetSnapshotResponse>({ queryKey: queryKeys.snapshotAll }, (snap) =>
        snap ? create(GetSnapshotResponseSchema, { ...snap, suggestions: snap.suggestions.filter((s) => s.id !== suggestionId) }) : snap,
      );
    },
    onSettled: () => queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll }),
  });
}

/** Turns Keep going on or off for one agent, or sets its cap (DECISIONS 288). The snapshot shows the row it returns. */
export function useSetKeepGoing() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationKey: ["setKeepGoing"],
    mutationFn: async (req: { botKey: string; on: boolean; cap?: number; timeZone?: string }) =>
      (await data.setKeepGoing({ ...req, client: thisClient() })).keepGoing,
    onSuccess: (k) => {
      if (!k) return;
      queryClient.setQueriesData<GetSnapshotResponse>({ queryKey: queryKeys.snapshotAll }, (snap) =>
        snap ? create(GetSnapshotResponseSchema, { ...snap, keepGoing: [...snap.keepGoing.filter((x) => x.botKey !== k.botKey), k] }) : snap,
      );
    },
    onSettled: () => queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll }),
  });
}

/** Why the newest star or unstar was refused, from any place it was made; undefined once one goes through. */
export function useFavoriteError(): string | undefined {
  const states = useMutationState({ filters: { mutationKey: FAVORITE_MUTATION }, select: (m) => m.state });
  const last = states.at(-1);
  if (last?.status !== "error") return undefined;
  const e = last.error;
  return e instanceof ConnectError ? e.rawMessage : e instanceof Error ? e.message : "The star did not go through. Try again.";
}

/**
 * What changed in the tools Semper connects to and in each agent's setup,
 * newest first (ListUpdates, DECISIONS 149). A read.
 */
export function useUpdates(filter: UpdatesFilter = {}) {
  const { data } = useSemper();
  return useQuery({
    queryKey: queryKeys.updates(filter),
    queryFn: ({ signal }) =>
      data.listUpdates({ botKey: filter.botKey ?? "", provider: filter.provider ?? "", toolsOnly: filter.toolsOnly ?? false, limit: filter.limit ?? 0 }, { signal }),
  });
}

/** Marks every update up to one as seen (MarkUpdatesSeen): the sidebar's quiet count goes. Sends nothing to any agent. */
export function useMarkUpdatesSeen() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (throughSeq: bigint) => data.markUpdatesSeen({ throughSeq }),
    onSettled: () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll });
      void queryClient.invalidateQueries({ queryKey: queryKeys.updatesAll });
    },
  });
}

/**
 * Hooks (DECISIONS 218): every hook, or one agent's, with where the hooks
 * door listens. A Semper without hooks answers with none.
 */
export function useHooks(botKey = "") {
  const { data } = useSemper();
  return useQuery({
    queryKey: queryKeys.hooks(botKey),
    queryFn: ({ signal }) => data.listHooks({ botKey }, { signal }),
    retry: false,
  });
}

/** Each hook's name by id, for the run divider and the messages a hook sent. Empty until it loads. */
export function useHookNames(): ReadonlyMap<string, string> {
  const hooks = useHooks();
  return useMemo(() => new Map((hooks.data?.hooks ?? []).map((h) => [h.id, h.name])), [hooks.data]);
}

/** After a change to a hook: the hooks, their logs, the Inbox and the mailboxes read again. */
function hooksChanged(queryClient: ReturnType<typeof useQueryClient>) {
  void queryClient.invalidateQueries({ queryKey: queryKeys.hooksAll });
  void queryClient.invalidateQueries({ queryKey: queryKeys.hookEventsAll });
  void queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll });
  void queryClient.invalidateQueries({ queryKey: queryKeys.mailboxes });
}

export type HookInit = MessageInitShape<typeof HookSchema>;

/**
 * Saves a hook (SaveHook). A new one starts off. A webhook's secret comes in
 * the answer on create or with newSecret, once: it is never kept in a query.
 */
export function useSaveHook() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (req: { hook: HookInit; baseVersion?: string; newSecret?: boolean }) =>
      data.saveHook({ hook: req.hook, baseVersion: req.baseVersion ?? "", newSecret: req.newSecret ?? false }),
    onSettled: () => hooksChanged(queryClient),
  });
}

/** Turns a hook on, or pauses one, or every hook with all (SetHookState). */
export function useSetHookState() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (req: { hookId?: string; state: HookState; all?: boolean }) =>
      data.setHookState({ hookId: req.hookId ?? "", state: req.state, all: req.all ?? false }),
    onSettled: () => hooksChanged(queryClient),
  });
}

/** Deletes a hook (RemoveHook). Its log stays; a webhook's secret is forgotten. */
export function useRemoveHook() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (hookId: string) => data.removeHook({ hookId }),
    onSettled: () => hooksChanged(queryClient),
  });
}

/** One hook's log, newest first (ListHookEvents). */
export function useHookEvents(hookId: string, enabled = true) {
  const { data } = useSemper();
  return useQuery({
    queryKey: queryKeys.hookEvents(hookId),
    queryFn: ({ signal }) => data.listHookEvents({ hookId, limit: 20 }, { signal }).then((r) => r.events),
    enabled: enabled && hookId !== "",
  });
}

/** Sends or drops events that wait for a click (DecideHookEvents). Each send is the person's own. */
export function useDecideHookEvents() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (req: { hookId: string; eventIds: string[]; decision: HookDecision }) => data.decideHookEvents(req),
    onSettled: () => hooksChanged(queryClient),
  });
}

/** Connected mailboxes and the presets (ListMailboxes). Read again every 15 s while shown: the watcher's state is not an event. */
export function useMailboxes(enabled = true) {
  const { data } = useSemper();
  return useQuery({
    queryKey: queryKeys.mailboxes,
    queryFn: ({ signal }) => data.listMailboxes({}, { signal }),
    enabled,
    retry: false,
    refetchInterval: 15_000,
  });
}

export type MailboxInit = MessageInitShape<typeof ConnectMailboxRequestSchema>;

/** Connects a mailbox (ConnectMailbox). The app password is write only: to the keychain, never kept here. */
export function useConnectMailbox() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (req: MailboxInit) => data.connectMailbox(req).then((r) => r.mailbox),
    onSettled: () => hooksChanged(queryClient),
  });
}

/** Disconnects a mailbox and forgets its password (DisconnectMailbox). Its hooks stop. */
export function useDisconnectMailbox() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (mailboxId: string) => data.disconnectMailbox({ mailboxId }),
    onSettled: () => hooksChanged(queryClient),
  });
}

/**
 * Semper's own bots, their connectors and where they think (ListSemperBots,
 * DECISIONS 339). `waiting`: read again every 2 s, while a sign-in in the
 * browser is not finished.
 */
export function useSemperBots(waiting = false) {
  const { data } = useSemper();
  return useQuery({
    queryKey: queryKeys.semperBots,
    queryFn: ({ signal }) => data.listSemperBots({}, { signal }),
    retry: false,
    refetchInterval: waiting ? 2_000 : false,
  });
}

/** How the person's own bots on this computer reach Semper (DECISIONS 353): the command to copy. */
export function useOwnBotSetup() {
  const { data } = useSemper();
  return useQuery({ queryKey: queryKeys.ownBots, queryFn: ({ signal }) => data.getOwnBotSetup({}, { signal }), retry: false, staleTime: Infinity });
}

/** After a change to a bot or a connector: the bots read again, and the agents in the sidebar. */
function botsChanged(queryClient: ReturnType<typeof useQueryClient>) {
  return Promise.all([
    queryClient.invalidateQueries({ queryKey: queryKeys.semperBots }),
    queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll }),
  ]);
}

export type SemperBotInit = MessageInitShape<typeof SemperBotSchema>;

/** Makes a bot, or changes one (SaveSemperBot). A change names the version it started from. */
export function useSaveSemperBot() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (req: { bot: SemperBotInit; baseVersion?: string }) => (await data.saveSemperBot({ bot: req.bot, baseVersion: req.baseVersion ?? "" })).bot,
    onSettled: () => void botsChanged(queryClient),
  });
}

/** Puts a bot away, or takes it back (ArchiveSemperBot). Its chats stay. */
export function useArchiveSemperBot() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (req: { botId: string; archived: boolean }) => (await data.archiveSemperBot(req)).bot,
    onSettled: () => void botsChanged(queryClient),
  });
}

/** What a bot remembers from one chat to the next, and its last changes (GetSemperBotMemory, DECISIONS 380). */
export function useBotMemory(botId: string) {
  const { data } = useSemper();
  return useQuery({
    queryKey: queryKeys.botMemory(botId),
    queryFn: async ({ signal }) => (await data.getSemperBotMemory({ botId }, { signal })).memory ?? null,
    retry: false,
  });
}

/** Changes what it remembers, from the version you started from, or clears it for good (SetSemperBotMemory). */
export function useSetBotMemory(botId: string) {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (req: { text: string; baseVersion: string; clear?: boolean }) => (await data.setSemperBotMemory({ botId, ...req })).memory,
    // Refused because the bot changed it meanwhile: read how it is now.
    onSettled: () => queryClient.invalidateQueries({ queryKey: queryKeys.botMemory(botId) }),
  });
}

/** Adds a connector for your bots (AddBotConnector). The token is write only: to the keychain, never kept here. */
export function useAddBotConnector() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (req: { name: string; url: string; token: string }) => (await data.addBotConnector(req)).connector,
    onSettled: () => void botsChanged(queryClient),
  });
}

/** Starts a connector's sign-in (SignInBotConnector): the page to open in the browser. */
export function useSignInBotConnector() {
  const { data } = useSemper();
  return useMutation({ mutationFn: async (connectorId: string) => (await data.signInBotConnector({ connectorId })).url });
}

/** Changes a connector, checks it again, or gives it a new token (SetBotConnector). */
export function useSetBotConnector() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (req: { connectorId: string; name?: string; askAll?: boolean; check?: boolean; token?: string }) => (await data.setBotConnector(req)).connector,
    onSettled: () => void botsChanged(queryClient),
  });
}

/** Forgets a connector and its token (RemoveBotConnector). */
export function useRemoveBotConnector() {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (connectorId: string) => data.removeBotConnector({ connectorId }),
    onSettled: () => void botsChanged(queryClient),
  });
}
