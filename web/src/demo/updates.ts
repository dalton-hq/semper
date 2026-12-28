// Updates on the demo source, answered like the daemon (internal/api/updates.go,
// DECISIONS 149): a few days of changes to the made-up tools and agents, newest
// first, the first three unseen; a seen mark that only moves forward; each
// tool's version on its status.
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import {
  ListUpdatesRequestSchema,
  ListUpdatesResponseSchema,
  MarkUpdatesSeenRequestSchema,
  MarkUpdatesSeenResponseSchema,
  UpdateKind,
  UpdateSchema,
  type ProviderStatus,
  type Update,
  type WatchEventsResponse,
} from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";

interface Options {
  now: Date;
  /** Plain Vite's extra providers are there: Claude Desktop. */
  everyAsk: boolean;
  emit: (type: string, entity: WatchEventsResponse["entity"]) => void;
}

const H = 3_600_000;
const D = 24 * H;

type Init = Omit<MessageInitShape<typeof UpdateSchema>, "seq" | "at" | "$typeName"> & { ago: number; plainViteOnly?: boolean };

/** The demo's changes, newest first. */
const CHANGES: Init[] = [
  {
    ago: 40 * 60_000,
    provider: "claude",
    botKey: "claude:demo-blog",
    kind: UpdateKind.DESCRIPTION,
    from: "Drafts posts for the site.",
    to: "Drafts posts and opens pull requests on the site.",
  },
  { ago: 3 * H, provider: "hermes", kind: UpdateKind.VERSION, from: "0.21.0", to: "0.21.1" },
  {
    ago: 5 * H,
    provider: "hermes",
    botKey: "hermes:demo-research",
    kind: UpdateKind.ROUTINE_SCHEDULE,
    subject: "Weekly brief",
    from: "Fridays at 16:00",
    to: "Mondays at 09:00",
  },
  { ago: 26 * H, provider: "claude", botKey: "claude:demo-triage", kind: UpdateKind.ROUTINE_PAUSED, subject: "Weekend digest" },
  { ago: 28 * H, provider: "claude-desktop", kind: UpdateKind.VERSION, from: "1.1.3800", to: "1.1.3830", plainViteOnly: true },
  { ago: 3 * D, provider: "claude", botKey: "claude:demo-blog", kind: UpdateKind.RENAMED, from: "posts", to: "blog" },
  { ago: 3 * D + 2 * H, provider: "claude", botKey: "claude:demo-inbox", kind: UpdateKind.ROUTINE_ADDED, subject: "Inbox sweep", to: "Every 2 hours" },
  { ago: 4 * D, provider: "hermes", botKey: "hermes:demo-digest", kind: UpdateKind.GONE, from: "digest" },
];

/** How many of the newest are unseen when the demo starts. */
const UNSEEN = 3;

/** Each demo tool's version on its status, as GetProviderStatus carries it. */
const VERSIONS: Record<string, { version: string; previous?: string; ago?: number; says: boolean }> = {
  hermes: { version: "0.21.1", previous: "0.21.0", ago: 3 * H, says: true },
  claude: { version: "", says: false },
  "claude-routines": { version: "", says: false },
  "claude-desktop": { version: "1.1.3830", previous: "1.1.3800", ago: 28 * H, says: true },
};

export function updatesDemo(o: Options) {
  const at = (ago: number) => timestampFromDate(new Date(o.now.getTime() - ago));
  const changes = CHANGES.filter((c) => o.everyAsk || !c.plainViteOnly);
  const all: Update[] = changes.map(({ ago, plainViteOnly: _, ...u }, i) =>
    create(UpdateSchema, { ...u, id: `upd_demo-${i}`, seq: BigInt(100 - i), at: at(ago) }),
  );
  let seen = all[UNSEEN]?.seq ?? 0n;
  const newest = all[0]?.seq ?? 0n;
  const marked = (u: Update) => create(UpdateSchema, { ...u, seen: u.seq <= seen });

  const methods: Pick<SemperData, "listUpdates" | "markUpdatesSeen"> = {
    async listUpdates(req) {
      const r = create(ListUpdatesRequestSchema, req);
      const limit = Math.min(500, r.limit > 0 ? r.limit : 100);
      const list = all.filter(
        (u) =>
          (!r.botKey || u.botKey === r.botKey) &&
          (!r.provider || u.provider === r.provider) &&
          (!r.toolsOnly || u.botKey === "") &&
          (r.beforeSeq === 0n || u.seq < r.beforeSeq),
      );
      return create(ListUpdatesResponseSchema, { updates: list.slice(0, limit).map(marked), seenThroughSeq: seen });
    },
    async markUpdatesSeen(req) {
      const r = create(MarkUpdatesSeenRequestSchema, req);
      const through = r.throughSeq < newest ? r.throughSeq : newest;
      if (through > seen) {
        seen = through;
        o.emit("updates.seen", { case: undefined });
      }
      return create(MarkUpdatesSeenResponseSchema, { seenThroughSeq: seen });
    },
  };

  return {
    methods,
    /** Updates after the seen mark: the sidebar's quiet count. */
    unseen: () => all.filter((u) => u.seq > seen).length,
    /** A provider's status with its tool's version. */
    withVersion: (p: ProviderStatus): Partial<ProviderStatus> => {
      const v = VERSIONS[p.provider];
      if (!v) return {};
      return {
        version: v.version,
        previousVersion: v.previous ?? "",
        versionSince: v.ago !== undefined ? at(v.ago) : v.version ? at(6 * D) : undefined,
        saysVersion: v.says,
      };
    },
  };
}
