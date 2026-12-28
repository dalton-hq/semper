// Favorites on the demo source, answered like the daemon (internal/api/favorites.go,
// internal/engine/favorites.go): the same checks and sentences, a new star last, a
// second star in its place, nothing recorded when nothing changes, and an event for
// every change.
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  FavoriteSchema,
  SetFavoriteRequestSchema,
  SetFavoriteResponseSchema,
  type Bot,
  type Favorite,
  type Group,
  type WatchEventsResponse,
} from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { providerName } from "../lib/proto";

interface Options {
  bots: () => readonly Bot[];
  groups: () => readonly Group[];
  emit: (type: string, entity: WatchEventsResponse["entity"]) => void;
  clock: () => Date;
  /** Bot keys starred when the demo starts (plain Vite shows one). */
  start?: { botKeys: string[]; at: Date };
}

function refused(msg: string, code: Code): ConnectError {
  return new ConnectError(msg, code);
}

export function favoritesDemo(o: Options) {
  let stars: Favorite[] = (o.start?.botKeys ?? []).map((botKey) =>
    create(FavoriteSchema, { botKey, starred: true, starredAt: timestampFromDate(o.start!.at) }),
  );
  const same = (f: Favorite, botKey: string, groupId: string) => (botKey ? f.botKey === botKey : f.groupId === groupId);

  const methods: Pick<SemperData, "setFavorite"> = {
    async setFavorite(req) {
      const r = create(SetFavoriteRequestSchema, req);
      if (!r.botKey && !r.groupId) throw refused("Say which agent or group to star.", Code.InvalidArgument);
      if (r.botKey && r.groupId) throw refused("Star one agent or one group at a time.", Code.InvalidArgument);
      const cur = stars.find((f) => same(f, r.botKey, r.groupId));
      if (Boolean(cur) === r.starred) {
        return create(SetFavoriteResponseSchema, { favorite: cur ?? create(FavoriteSchema, { botKey: r.botKey, groupId: r.groupId }) });
      }
      if (r.starred) {
        if (r.botKey) {
          const b = o.bots().find((x) => x.botKey === r.botKey);
          if (!b) throw refused(`Semper does not know the agent ${r.botKey}.`, Code.NotFound);
          if (b.gone) throw refused(`${b.name} was removed from ${providerName(b.provider)}, so it cannot be starred.`, Code.FailedPrecondition);
        } else {
          const g = o.groups().find((x) => x.id === r.groupId);
          if (!g) throw refused("There is no such group.", Code.NotFound);
          if (g.archived) throw refused(`${g.name} is archived. Restore it to star it.`, Code.FailedPrecondition);
        }
        const f = create(FavoriteSchema, { botKey: r.botKey, groupId: r.groupId, starred: true, starredAt: timestampFromDate(o.clock()) });
        stars = [...stars, f];
        o.emit("favorite.starred", { case: "favorite", value: f });
        return create(SetFavoriteResponseSchema, { favorite: f });
      }
      const off = create(FavoriteSchema, { ...cur!, starred: false });
      stars = stars.filter((f) => !same(f, r.botKey, r.groupId));
      o.emit("favorite.unstarred", { case: "favorite", value: off });
      return create(SetFavoriteResponseSchema, { favorite: off });
    },
  };

  return {
    methods,
    /** Every star, in the order starred, for the snapshot. */
    all: (): Favorite[] => [...stars],
  };
}
