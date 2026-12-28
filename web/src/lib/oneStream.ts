// One stream for all of a browser's tabs, for a feed whose every message is
// the whole state. Semper speaks plain http on loopback, so a
// browser allows 6 connections to it: a stream held by each tab made the next
// tab hang. WatchEvents has its own way (liveShare.ts), since its events
// build on each other. Here a tab that missed some needs only the newest one.
//
// One tab holds the Web Lock and the stream, and posts each message on a
// BroadcastChannel of the same name. A tab that opens says hello and gets the
// newest one. When the tab that leads goes, the lock passes on. A tab that
// shows, or opens in front, and gets no answer takes the lead: a browser may
// put a hidden tab to sleep. Without Web Locks or BroadcastChannel each tab follows by itself.
import { browserEnv, type ChannelLike, type ShareEnv } from "./liveShare";

/** How long a tab that shows waits for the tab that leads. */
export const ANSWER_MS = 3_000;

type Said = { kind: "hello" } | { kind: "state"; state?: Uint8Array };

export interface OneStream<T> {
  /** The lock's and the channel's name. A new version of the messages takes a new one. */
  name: string;
  /** Follows the feed, over drops, until the signal ends. It returns before that only when there is no such feed. */
  follow: (signal: AbortSignal, say: (message: T) => void) => Promise<void>;
  pack: (message: T) => Uint8Array;
  unpack: (state: Uint8Array) => T;
  take: (message: T) => void;
  env?: ShareEnv;
  /** Where pagehide, pageshow and visibilitychange come. Tests give each tab its own. */
  page?: EventTarget;
}

/** Follows the feed in one tab for all. The answer ends this tab's part. */
export function oneStream<T>({ name, follow, pack, unpack, take, env = browserEnv(), page = window }: OneStream<T>): () => void {
  let part: AbortController | undefined;
  let none = false; // Semper has no such feed: it was asked once
  let look = () => {};

  const join = () => {
    if (part || none) return;
    const here = (part = new AbortController());
    const { signal } = here;
    const { locks, openChannel } = env;
    if (!locks || !openChannel) {
      void follow(signal, take);
      return;
    }
    let leads = false;
    let newest: Uint8Array | undefined;
    let waits: ReturnType<typeof setTimeout> | undefined;
    const answered = () => clearTimeout(waits);
    const channel: ChannelLike = openChannel(name, (message) => {
      const m = message as Said;
      if (signal.aborted) return;
      if (m.kind === "hello" && leads) channel.post({ kind: "state", state: newest } satisfies Said);
      if (m.kind !== "state") return;
      answered();
      if (!leads && m.state) take(unpack(m.state));
    });

    const lead = async (mine: AbortSignal) => {
      if (mine.aborted || none) return;
      answered();
      leads = true;
      await follow(mine, (message) => {
        newest = pack(message);
        channel.post({ kind: "state", state: newest } satisfies Said);
        take(message);
      });
      if (mine.aborted) return;
      leads = false;
      none = true;
    };
    /** Waits for the lead, or takes it. When another tab takes it from here, the stream here ends and this tab waits again. */
    let asked: AbortController | undefined;
    const want = (steal: boolean) => {
      asked?.abort(); // one place in the line is enough
      const mine = (asked = new AbortController());
      let led = false;
      signal.addEventListener("abort", () => mine.abort(), { once: true });
      locks
        .request(name, steal ? { steal } : { signal: mine.signal }, () => {
          led = true;
          return lead(mine.signal);
        })
        .catch(() => {
          if (!led) return;
          leads = false;
          mine.abort();
          if (!signal.aborted) want(false);
        });
    };
    const hello = () => {
      channel.post({ kind: "hello" } satisfies Said);
      if (!env.visible()) return;
      answered();
      waits = setTimeout(() => {
        if (!signal.aborted && !leads && !none && env.visible()) want(true);
      }, ANSWER_MS);
    };
    look = () => {
      if (!signal.aborted && !leads && !none && env.visible()) hello();
    };
    signal.addEventListener("abort", () => {
      answered();
      channel.close();
    });
    hello(); // a tab that opens in front tells of no change to visible
    want(false);
  };
  const leave = () => {
    part?.abort();
    part = undefined;
  };
  const shows = () => look();

  page.addEventListener("pagehide", leave);
  page.addEventListener("pageshow", join);
  page.addEventListener("visibilitychange", shows);
  join();
  return () => {
    page.removeEventListener("pagehide", leave);
    page.removeEventListener("pageshow", join);
    page.removeEventListener("visibilitychange", shows);
    leave();
  };
}
