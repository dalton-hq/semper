import { useSetFavorite, useSnapshot } from "../lib/data";
import { isStarred, starLabel, type FavoriteTarget } from "../lib/favorites";
import { StarGlyph } from "./Icons";

/**
 * The star in a thread's top bar (DECISIONS 114): stars or unstars the agent
 * or group on screen. A tool icon, filled when starred; never a light.
 */
export function TopbarStar({ target, name }: { target: FavoriteTarget; name: string }) {
  const snap = useSnapshot();
  const set = useSetFavorite();
  const starred = isStarred(snap.data, target);
  const label = starLabel(name, starred);
  return (
    <button
      type="button"
      className="icon-button topbar-star"
      data-starred={starred || undefined}
      aria-label={label}
      title={label}
      onClick={() => set.mutate({ ...target, starred: !starred })}
    >
      <StarGlyph filled={starred} />
    </button>
  );
}
