// One event stream per browser, not per tab (DECISIONS 165). The daemon
// serves plain http on loopback, so browsers speak HTTP/1.1 to it and allow 6
// connections to its host; WatchEvents holds one for as long as a page lives,
// so the 7th tab (or the 7th full load, with pages kept for Back) used to hang.
//
// One tab, the leader, holds the Web Lock SHARE_NAME and the stream, and posts
// each event on a BroadcastChannel of the same name; the other tabs apply what
// it posts. When the leader goes (closed, reloaded, kept for Back), the lock
// passes to the next tab, which follows WatchEvents from the last seq it applied.
//
// Each posted event carries the seq before it (`from`), so a tab knows when it
// missed some. Then it asks the leader to post them again (tabs keep the last
// few hundred), or fetches the snapshot when they are gone, as on a reset.
// A page kept for Back holds nothing: pagehide closes the stream and the
// channel and gives the lock up; pageshow joins again and catches up the same
// way. A tab that asks and gets no answer while it shows takes the lead.
//
// Without Web Locks or BroadcastChannel each tab follows its own stream.
//
// The stream also says whether Semper answers at all (DECISIONS 325): it sends
// a heartbeat, so a page whose stream opened and gave one is live. The leader
// posts each change, and its answer to a hello carries where it stands.
import { fromBinary, toBinary } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { WatchEventsResponseSchema, type WatchEventsResponse } from "../gen/semper/v1/semper_pb";

/** The lock and channel name. A new version of the messages takes a new name. */
export const SHARE_NAME = "semper.events.v1";

/** The part of navigator.locks used here. */
export interface LockManagerLike {
  request(name: string, options: { signal?: AbortSignal; steal?: boolean }, callback: () => Promise<void>): Promise<void>;
}

/** One open BroadcastChannel. */
export interface ChannelLike {
  post(message: unknown): void;
  close(): void;
}

/** What the browser gives. Without locks or a channel, each tab follows its own stream. */
export interface ShareEnv {
  locks?: LockManagerLike;
  openChannel?: (name: string, onMessage: (message: unknown) => void) => ChannelLike;
  /** True while the page shows. */
  visible: () => boolean;
}

/** The browser's Web Locks and BroadcastChannel, where it has them. */
export function browserEnv(): ShareEnv {
  const locks = typeof navigator === "undefined" ? undefined : (navigator as Partial<Navigator>).locks;
  const Channel = typeof BroadcastChannel === "undefined" ? undefined : BroadcastChannel;
  return {
    locks: locks ? { request: (name, options, callback) => locks.request(name, options, callback) } : undefined,
    openChannel: Channel
      ? (name, onMessage) => {
          const c = new Channel(name);
          c.onmessage = (e) => onMessage(e.data);
          return { post: (m) => c.postMessage(m), close: () => c.close() };
        }
      : undefined,
    visible: () => typeof document === "undefined" || document.visibilityState === "visible",
  };
}

/** Whether Semper answers this browser: it does, it does not, or it no longer knows this sign-in. */
export type Alive = "up" | "down" | "signed_out";

/** An event as posted: the seq before it, its seq and its bytes. */
interface Posted {
  from: bigint;
  seq: bigint;
  data: Uint8Array;
}

type Message =
  | { kind: "event"; event: Posted }
  | { kind: "reset" }
  /** Whether the leader's stream reaches Semper. */
  | { kind: "alive"; alive: Alive }
  /** A tab asks where the leader is, and for what it missed after its seq. */
  | { kind: "hello"; tab: string; after: bigint }
  /** The leader's answer: its seq, and the events after the asker's (null when it no longer has them all). */
  | { kind: "at"; tab: string; seq: bigint; events: Posted[] | null; alive?: Alive };

function isMessage(m: unknown): m is Message {
  return typeof m === "object" && m !== null && typeof (m as { kind?: unknown }).kind === "string";
}

interface Timing {
  /** How long a tab waits for the leader to answer before it takes the lead (only while it shows). */
  helloWaitMs: number;
  backoffMs: number;
  maxBackoffMs: number;
  /** How many events a tab keeps to post again. */
  keep: number;
}

const TIMING: Timing = { helloWaitMs: 3_000, backoffMs: 1_000, maxBackoffMs: 10_000, keep: 500 };

export interface FollowOptions {
  /** The seq of the snapshot the tab shows. */
  after: bigint;
  /** WatchEvents after a seq. */
  watch: (afterSeq: bigint, signal: AbortSignal) => AsyncIterable<WatchEventsResponse>;
  /** Applies one event in this tab, once and in order. Not called for heartbeats or resets. */
  apply: (ev: WatchEventsResponse) => void;
  /** Fetches everything again; resolves to the fresh snapshot's seq. */
  refresh: () => Promise<bigint>;
  /** Semper stopped answering, or answers again. Not called while nothing changes; a tab starts as "up", since its snapshot loaded. */
  onAlive?: (alive: Alive) => void;
  env: ShareEnv;
  /** This tab's name on the channel. */
  tab?: string;
  timing?: Partial<Timing>;
}

export interface Follow {
  /** pagehide: close the stream and the channel and give the lead up, so a page kept for Back holds nothing. */
  pause(): void;
  /** pageshow from the back/forward cache: join again and catch up. */
  resume(): void;
  /** The page shows again: catch up on what it missed while hidden. */
  poke(): void;
  stop(): void;
}

function sleep(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    const t = setTimeout(resolve, ms);
    signal.addEventListener("abort", () => {
      clearTimeout(t);
      resolve();
    });
  });
}

function newTabName(): string {
  return typeof crypto !== "undefined" && "randomUUID" in crypto ? crypto.randomUUID() : `${Date.now()}-${Math.random()}`;
}

/** Follows WatchEvents for this tab, through the leader's stream where the browser allows it. */
export function followEvents(opts: FollowOptions): Follow {
  const timing = { ...TIMING, ...opts.timing };
  const { env } = opts;
  const locks = env.locks;
  const openChannel = env.openChannel;
  const tab = opts.tab ?? newTabName();

  let after = opts.after;
  let on = false;
  let leading = false;
  let channel: ChannelLike | undefined;
  let streamCtrl: AbortController | undefined;
  let lockCtrl: AbortController | undefined;
  let helloTimer: ReturnType<typeof setTimeout> | undefined;
  let kept: Posted[] = [];
  let alive: Alive = "up";

  const setAlive = (next: Alive, post: boolean) => {
    if (post && next !== alive) channel?.post({ kind: "alive", alive: next } satisfies Message);
    if (next === alive) return;
    alive = next;
    opts.onAlive?.(next);
  };

  // Events, catch-ups and refreshes run one at a time, in order.
  let queue: Promise<void> = Promise.resolve();
  const serial = (fn: () => void | Promise<void>): Promise<void> => {
    queue = queue.then(fn).catch(() => {
      // A failed refresh: the next event or catch-up tries again.
    });
    return queue;
  };

  const refresh = async () => {
    after = await opts.refresh();
  };

  const keep = (p: Posted) => {
    kept.push(p);
    if (kept.length > timing.keep) kept.shift();
  };

  /** The events after a seq, or null when the oldest kept does not reach back to it. */
  const since = (seq: bigint): Posted[] | null => {
    const missed = kept.filter((p) => p.seq > seq);
    if (missed.length === 0) return [];
    return missed[0]!.from <= seq ? missed : null;
  };

  /** An event the leader posted: applied once, or the snapshot when some before it were missed. */
  const take = async (p: Posted) => {
    if (p.seq <= after) return;
    if (p.from > after) {
      await refresh();
      return;
    }
    const ev = fromBinary(WatchEventsResponseSchema, p.data);
    after = p.seq;
    keep(p);
    opts.apply(ev);
  };

  /** WatchEvents from `after` until the signal: this tab's own, or the leader's posted to the rest. */
  const stream = async (signal: AbortSignal, post: boolean) => {
    let backoff = timing.backoffMs;
    while (!signal.aborted) {
      try {
        for await (const ev of opts.watch(after, signal)) {
          if (signal.aborted) return;
          backoff = timing.backoffMs;
          setAlive("up", post);
          if (ev.reset) {
            // The store may have been rebuilt: what tabs kept may not hold any more.
            kept = [];
            if (post) channel?.post({ kind: "reset" } satisfies Message);
            let failed = false;
            await serial(() => refresh().catch(() => void (failed = true)));
            if (failed) throw new Error("the snapshot did not load");
            // Follow from the fresh snapshot's seq.
            break;
          }
          if (ev.seq === 0n) continue; // a heartbeat
          await serial(() => {
            if (signal.aborted || ev.seq <= after) return;
            if (post) {
              // Posted first: a handler that throws here costs the other tabs nothing.
              const p: Posted = { from: after, seq: ev.seq, data: toBinary(WatchEventsResponseSchema, ev) };
              keep(p);
              channel?.post({ kind: "event", event: p } satisfies Message);
            }
            after = ev.seq;
            opts.apply(ev);
          });
        }
      } catch (err) {
        if (signal.aborted) return;
        setAlive(ConnectError.from(err).code === Code.Unauthenticated ? "signed_out" : "down", post);
        await sleep(backoff, signal);
        backoff = Math.min(timing.maxBackoffMs, backoff * 2);
      }
    }
  };

  const dropStream = () => {
    streamCtrl?.abort();
    streamCtrl = undefined;
    leading = false;
  };

  const lead = async (claim: AbortController) => {
    if (!on || lockCtrl !== claim) return;
    leading = true;
    clearTimeout(helloTimer);
    const ctrl = new AbortController();
    streamCtrl = ctrl;
    await stream(ctrl.signal, true);
    if (streamCtrl === ctrl) dropStream();
  };

  /** Waits for the lock (or takes it), then leads until it leaves. */
  const claim = (steal = false) => {
    if (!locks) return;
    lockCtrl?.abort();
    const ctrl = new AbortController();
    lockCtrl = ctrl;
    // A steal cannot carry a signal: it is granted at once.
    locks.request(SHARE_NAME, steal ? { steal: true } : { signal: ctrl.signal }, () => lead(ctrl)).catch(() => {
      // Aborted while waiting: this tab left or claimed again. Taken while held: another tab leads now.
      if (lockCtrl !== ctrl || !on) return;
      dropStream();
      claim();
      hello();
    });
  };

  /** Asks the leader where it is and for what this tab missed; takes the lead when nobody answers while it shows. */
  const hello = () => {
    if (!channel || leading) return;
    channel.post({ kind: "hello", tab, after } satisfies Message);
    clearTimeout(helloTimer);
    helloTimer = setTimeout(() => {
      helloTimer = undefined;
      if (on && !leading && env.visible()) claim(true);
    }, timing.helloWaitMs);
  };

  const onMessage = (m: unknown) => {
    if (!on || !isMessage(m)) return;
    switch (m.kind) {
      case "event":
        if (!leading) void serial(() => take(m.event));
        return;
      case "reset":
        if (leading) return;
        kept = [];
        void serial(refresh);
        return;
      case "alive":
        if (!leading) setAlive(m.alive, false);
        return;
      case "hello":
        if (leading) channel?.post({ kind: "at", tab: m.tab, seq: after, events: since(m.after), alive } satisfies Message);
        return;
      case "at":
        if (m.tab !== tab || leading) return;
        clearTimeout(helloTimer);
        helloTimer = undefined;
        if (m.alive) setAlive(m.alive, false);
        void serial(async () => {
          for (const p of m.events ?? []) await take(p);
          if (after < m.seq) await refresh();
        });
        return;
    }
  };

  const join = () => {
    if (on) return;
    on = true;
    if (!locks || !openChannel) {
      const ctrl = new AbortController();
      streamCtrl = ctrl;
      void stream(ctrl.signal, false);
      return;
    }
    channel = openChannel(SHARE_NAME, onMessage);
    claim();
    hello();
  };

  const leave = () => {
    if (!on) return;
    on = false;
    clearTimeout(helloTimer);
    helloTimer = undefined;
    lockCtrl?.abort();
    lockCtrl = undefined;
    dropStream();
    channel?.close();
    channel = undefined;
  };

  join();
  return {
    pause: leave,
    resume: join,
    poke: () => {
      if (on && !leading) hello();
    },
    stop: leave,
  };
}
