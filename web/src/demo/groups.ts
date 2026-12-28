// Saved groups on the demo source, answered like the daemon (internal/api/groups.go):
// the same checks and sentences, member states worked out from the agents
// when a group is read, and an event for every change.
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  ArchiveGroupRequestSchema,
  ArchiveGroupResponseSchema,
  GroupSchema,
  ListGroupsResponseSchema,
  MemberState,
  SaveGroupRequestSchema,
  SaveGroupResponseSchema,
  type Bot,
  type Group,
  type GroupMember,
  type WatchEventsResponse,
} from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { MAX_GROUP } from "../lib/groups";
import { providerName } from "../lib/proto";

interface Stored {
  id: string;
  name: string;
  members: string[];
  note: string;
  copiedFrom: string;
  version: number;
  createdAt: Date;
  updatedAt: Date;
  lastUsedAt?: Date;
  archived: boolean;
}

interface Options {
  bots: () => readonly Bot[];
  emit: (type: string, entity: WatchEventsResponse["entity"]) => void;
  clock: () => Date;
  /** When the demo night's group was made. */
  start: Date;
}

// The same patterns the daemon refuses (internal/secrets/credential.go), in short.
export const CREDENTIAL = [
  /\bbearer\s+[A-Za-z0-9\-._~+/]+=*/i,
  /\bsk-[A-Za-z0-9_-]{16,}/,
  /\b(ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}/,
  /\bgithub_pat_[A-Za-z0-9_]{20,}/,
  /\bxox[abposr]-[A-Za-z0-9-]{10,}/,
  /\bAKIA[0-9A-Z]{16}\b/,
  /-----BEGIN [A-Z ]*PRIVATE KEY-----/,
  /\b(password|passwd|secret|api[_-]?key|access[_-]?token|token)\s*[:=]\s*\S+/i,
];

function refused(msg: string, code: Code): ConnectError {
  return new ConnectError(msg, code);
}

export function groupsDemo(o: Options) {
  let seq = 1;
  let groups: Stored[] = [
    {
      id: "grp_demo-launch",
      name: "Launch team",
      members: ["claude:demo-blog", "hermes:demo-social", "hermes:demo-research"],
      note: "You are working on the v2 launch. Answer in one paragraph.",
      copiedFrom: "",
      version: 1,
      createdAt: new Date(o.start.getTime() - 3 * 24 * 3_600_000),
      updatedAt: new Date(o.start.getTime() - 3 * 24 * 3_600_000),
      archived: false,
    },
  ];

  const member = (key: string): GroupMember => {
    const b = o.bots().find((x) => x.botKey === key);
    const at = (state: MemberState, why: string) => ({ botKey: key, state, why }) as GroupMember;
    if (!b) return at(MemberState.UNKNOWN, "Semper does not know this agent.");
    if (b.gone) return at(MemberState.GONE, `Removed from ${providerName(b.provider)}.`);
    if (b.isGroup) return at(MemberState.CANNOT_SEND, `A ${providerName(b.provider)} group chat. Add its agents one by one.`);
    if (b.hidden) return at(MemberState.HIDDEN, `Hidden in ${providerName(b.provider)}. It still gets messages.`);
    return at(MemberState.READY, "");
  };

  const view = (g: Stored): Group =>
    create(GroupSchema, {
      id: g.id,
      name: g.name,
      members: g.members.map(member),
      note: g.note,
      copiedFrom: g.copiedFrom,
      version: `v${g.version}`,
      createdAt: timestampFromDate(g.createdAt),
      updatedAt: timestampFromDate(g.updatedAt),
      lastUsedAt: g.lastUsedAt ? timestampFromDate(g.lastUsedAt) : undefined,
      archived: g.archived,
    });

  const used = (g: Stored) => (g.lastUsedAt ?? g.createdAt).getTime();
  const all = () => [...groups].sort((a, b) => used(b) - used(a) || a.id.localeCompare(b.id)).map(view);

  const put = (g: Stored, type: string) => {
    groups = groups.some((x) => x.id === g.id) ? groups.map((x) => (x.id === g.id ? g : x)) : [...groups, g];
    o.emit(type, { case: "group", value: view(g) });
    return view(g);
  };

  const nameTaken = (id: string, name: string) => groups.some((g) => g.id !== id && !g.archived && g.name.toLowerCase() === name.trim().toLowerCase());

  const methods: Pick<SemperData, "listGroups" | "saveGroup" | "archiveGroup"> = {
    async listGroups() {
      return create(ListGroupsResponseSchema, { groups: all() });
    },
    async saveGroup(req) {
      const r = create(SaveGroupRequestSchema, req);
      const name = r.name.trim();
      if (!name) throw refused("Give the group a name.", Code.InvalidArgument);
      if ([...name].length > 60) throw refused("A group's name has at most 60 characters.", Code.InvalidArgument);
      if ([...r.note].length > 2000) throw refused("A group's note has at most 2,000 characters.", Code.InvalidArgument);
      if (CREDENTIAL.some((re) => re.test(r.note) || re.test(name))) {
        throw refused("This looks like a password or key. Semper does not send those to agents.", Code.InvalidArgument);
      }
      if (r.groupId && !r.baseVersion) throw refused("an edit needs base_version: the version you saw", Code.InvalidArgument);
      if (r.memberBotKeys.length === 0) throw refused("Pick at least one agent.", Code.InvalidArgument);
      if (r.memberBotKeys.length > MAX_GROUP) throw refused("A group holds at most 10 agents.", Code.InvalidArgument);
      if (new Set(r.memberBotKeys).size !== r.memberBotKeys.length) throw refused("Each agent can be in a group only once.", Code.InvalidArgument);
      const cur = groups.find((g) => g.id === r.groupId);
      for (const k of r.memberBotKeys) {
        if (!cur?.members.includes(k) && !o.bots().some((b) => b.botKey === k)) throw refused(`Semper does not know the agent ${k}.`, Code.NotFound);
      }
      if (r.groupId && !cur) throw refused("There is no such group.", Code.NotFound);
      if (cur && `v${cur.version}` !== r.baseVersion) throw refused("This group changed on another device. Look again.", Code.FailedPrecondition);
      if (nameTaken(r.groupId, name)) throw refused(`Another group is called ${name}.`, Code.AlreadyExists);
      const at = o.clock();
      seq += 1;
      const next: Stored = cur
        ? { ...cur, name, members: [...r.memberBotKeys], note: r.note, copiedFrom: r.copiedFrom, version: cur.version + 1, updatedAt: at }
        : { id: `grp_demo-${seq}`, name, members: [...r.memberBotKeys], note: r.note, copiedFrom: r.copiedFrom, version: 1, createdAt: at, updatedAt: at, archived: false };
      return create(SaveGroupResponseSchema, { group: put(next, "group.saved") });
    },
    async archiveGroup(req) {
      const r = create(ArchiveGroupRequestSchema, req);
      const cur = groups.find((g) => g.id === r.groupId);
      if (!cur) throw refused("There is no such group.", Code.NotFound);
      if (!r.archived && nameTaken(cur.id, cur.name)) throw refused(`Another group is called ${cur.name}.`, Code.AlreadyExists);
      if (cur.archived === r.archived) return create(ArchiveGroupResponseSchema, { group: view(cur) });
      const next = { ...cur, archived: r.archived, version: cur.version + 1, updatedAt: o.clock() };
      return create(ArchiveGroupResponseSchema, { group: put(next, "group.archived") });
    },
  };

  return {
    methods,
    /** Every group, for the snapshot. */
    all,
    /** Refuses a send to a group the agent is not in, an archived one, or one the demo does not have. */
    checkSend(groupId: string, botKey: string) {
      if (!groupId) return;
      const g = groups.find((x) => x.id === groupId);
      if (!g) throw refused("There is no such group.", Code.NotFound);
      if (g.archived) throw refused(`${g.name} is archived. Restore it to send to it.`, Code.FailedPrecondition);
      if (!g.members.includes(botKey)) throw refused("This agent is not in this group.", Code.InvalidArgument);
    },
    /** A send went to the group. */
    used(groupId: string) {
      const g = groups.find((x) => x.id === groupId);
      if (g) put({ ...g, lastUsedAt: o.clock() }, "group.used");
    },
  };
}
