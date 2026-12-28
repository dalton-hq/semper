import { useEffect, useRef } from "react";
import { ChatKind, type Chat } from "../gen/semper/v1/semper_pb";

/** How long after the words left a new chat still counts as theirs. */
const FOLLOW_MS = 30_000;

/**
 * Words written on a Semper bot's own page start a chat. Once it is there,
 * the page goes to it, so the run is in view without another click (DECISIONS
 * 352). `on`: the page may move now. `sending`: words written here are on
 * their way. A job's chat is never followed: a schedule started it, not you.
 */
export function useFollowNewChat(on: boolean, sending: boolean, chats: readonly Chat[], open: (chatId: string) => void) {
  const from = useRef<{ known: ReadonlySet<string>; at: number } | undefined>(undefined);
  useEffect(() => {
    if (sending) from.current = { known: from.current?.known ?? new Set(chats.map((c) => c.id)), at: Date.now() };
    const f = from.current;
    if (!f) return;
    if (!sending && Date.now() - f.at > FOLLOW_MS) {
      from.current = undefined;
      return;
    }
    const fresh = chats.find((c) => c.kind !== ChatKind.JOB && !f.known.has(c.id));
    if (!fresh) return;
    from.current = undefined;
    if (on) open(fresh.id);
  }, [on, sending, chats, open]);
}
