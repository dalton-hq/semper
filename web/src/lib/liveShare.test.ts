import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { WatchEventsResponseSchema, type WatchEventsResponse } from "../gen/semper/v1/semper_pb";
import { Code, ConnectError } from "@connectrpc/connect";
import { Channels, Locks } from "../test/tabs";
import { SHARE_NAME, followEvents, type Alive, type Follow, type ShareEnv } from "./liveShare";

// A browser's tabs, faked (test/tabs.ts), and the daemon's WatchEvents.

/** WatchEvents: the backlog after a seq, then live events; counts the streams open. */
class Server {
  log: WatchEventsResponse[] = [];
  open = 0;
  opened = 0;
  private wake = new Set<() => void>();
  private resets = 0;
  /** Set: Semper stopped, and every call fails this way. */
  private gone: Error | undefined;

  stop(err: Error) {
    this.gone = err;
    for (const w of [...this.wake]) w();
  }

  start() {
    this.gone = undefined;
  }

  emit(type: string) {
    this.log.push(create(WatchEventsResponseSchema, { seq: BigInt(this.log.length + 1), type }));
    for (const w of [...this.wake]) w();
  }

  /** Every open stream gets a reset and ends, as when the store was rebuilt. */
  reset() {
    this.resets++;
    for (const w of [...this.wake]) w();
  }

  watch = async function* (this: Server, after: bigint, signal: AbortSignal): AsyncGenerator<WatchEventsResponse> {
    this.open++;
    this.opened++;
    const resets = this.resets;
    try {
      if (this.gone) throw this.gone;
      yield create(WatchEventsResponseSchema, { heartbeat: true });
      let i = Number(after);
      while (!signal.aborted) {
        if (this.gone) throw this.gone;
        if (this.resets !== resets) {
          yield create(WatchEventsResponseSchema, { reset: true });
          return;
        }
        if (i < this.log.length) {
          yield this.log[i++]!;
          continue;
        }
        await new Promise<void>((resolve) => {
          const done = () => {
            this.wake.delete(done);
            resolve();
          };
          this.wake.add(done);
          signal.addEventListener("abort", done);
        });
      }
    } finally {
      this.open--;
    }
  };
}

interface Tab {
  follow: Follow;
  seen: bigint[];
  refreshes: number;
  visible: boolean;
  frozen: boolean;
  /** What onAlive said, in order. */
  alive: Alive[];
}

const tabs: Tab[] = [];
afterEach(() => {
  for (const t of tabs.splice(0)) t.follow.stop();
});

function browser() {
  const server = new Server();
  const channels = new Channels();
  const locks = new Locks();
  const open = (name: string, { after = 0n, shared = true, throws = false } = {}): Tab => {
    const tab: Tab = { follow: undefined as unknown as Follow, seen: [], refreshes: 0, visible: true, frozen: false, alive: [] };
    const env: ShareEnv = shared
      ? { locks, openChannel: channels.opener(() => tab.frozen), visible: () => tab.visible }
      : { visible: () => tab.visible };
    tab.follow = followEvents({
      tab: name,
      after,
      env,
      watch: (afterSeq, signal) => server.watch(afterSeq, signal),
      apply: (ev) => {
        tab.seen.push(ev.seq);
        if (throws) throw new Error("a handler failed");
      },
      refresh: async () => {
        tab.refreshes++;
        return BigInt(server.log.length);
      },
      onAlive: (s) => tab.alive.push(s),
      // Long enough that a busy computer does not make a tab take the lead from one that is only slow.
      timing: { helloWaitMs: 120, backoffMs: 5, maxBackoffMs: 20, keep: 3 },
    });
    tabs.push(tab);
    return tab;
  };
  return { server, channels, locks, open };
}

const seqs = (...n: number[]) => n.map(BigInt);
/** Longer than a tab waits for the leader to answer: by then a tab that got no answer took the lead. */
const settle = () => new Promise((r) => setTimeout(r, 240));

describe("followEvents", () => {
  it("keeps one stream for every tab, and each tab applies each event once, in order", async () => {
    const { server, open } = browser();
    const [a, b, c] = [open("a"), open("b"), open("c")];
    await vi.waitFor(() => expect(server.open).toBe(1));
    server.emit("run.updated");
    server.emit("bot.updated");
    for (const t of [a, b, c]) await vi.waitFor(() => expect(t.seen).toEqual(seqs(1, 2)));
    expect(server.opened).toBe(1);
  });

  it("says on every tab when Semper stops answering, and when it is back", async () => {
    const { server, open } = browser();
    const [a, b] = [open("a"), open("b")];
    const alone = open("alone", { shared: false });
    await vi.waitFor(() => expect(server.open).toBe(2));
    await settle();
    expect([a.alive, b.alive, alone.alive]).toEqual([[], [], []]); // nothing to say while it answers
    server.stop(new ConnectError("fetch failed", Code.Unavailable));
    for (const t of [a, b, alone]) await vi.waitFor(() => expect(t.alive).toEqual(["down"]));
    // A tab opened now hears it from the leader.
    const late = open("late");
    await vi.waitFor(() => expect(late.alive).toEqual(["down"]));
    server.start();
    for (const t of [a, b, alone, late]) await vi.waitFor(() => expect(t.alive).toEqual(["down", "up"]));
    server.emit("run.updated");
    await vi.waitFor(() => expect(b.seen).toEqual(seqs(1)));
  });

  it("tells a sign-in that ended from a Semper that stopped", async () => {
    const { server, open } = browser();
    const a = open("a");
    await vi.waitFor(() => expect(server.open).toBe(1));
    server.stop(new ConnectError("sign in again", Code.Unauthenticated));
    await vi.waitFor(() => expect(a.alive).toEqual(["signed_out"]));
  });

  it("names its lock and channel with a version, so tabs of another build keep apart", () => {
    expect(SHARE_NAME).toBe("semper.events.v1");
  });

  it("hands the stream to the next tab when the leader goes, from the last seq it applied", async () => {
    const { server, open } = browser();
    const a = open("a");
    await vi.waitFor(() => expect(server.open).toBe(1));
    const [b, c] = [open("b"), open("c")];
    server.emit("run.updated");
    for (const t of [a, b, c]) await vi.waitFor(() => expect(t.seen).toEqual(seqs(1)));

    a.follow.stop();
    // An event while no tab holds the stream still reaches the rest, once.
    server.emit("bot.updated");
    await vi.waitFor(() => expect(server.opened).toBe(2));
    server.emit("interrupt.created");
    for (const t of [b, c]) await vi.waitFor(() => expect(t.seen).toEqual(seqs(1, 2, 3)));
    expect(server.open).toBe(1);
    expect(b.refreshes + c.refreshes).toBe(0);
  });

  it("holds nothing while the page is kept for Back, and catches up when it shows again", async () => {
    const { server, open } = browser();
    const a = open("a");
    await vi.waitFor(() => expect(server.open).toBe(1));

    a.follow.pause(); // pagehide
    await vi.waitFor(() => expect(server.open).toBe(0));
    server.emit("run.updated");
    server.emit("bot.updated");

    a.follow.resume(); // pageshow, persisted
    await vi.waitFor(() => expect(a.seen).toEqual(seqs(1, 2)));
    expect(server.open).toBe(1);
    expect(a.refreshes).toBe(0);
  });

  it("gives the lead away on pagehide, and on pageshow follows the new leader and catches up", async () => {
    const { server, open } = browser();
    const a = open("a");
    await vi.waitFor(() => expect(server.open).toBe(1));
    const b = open("b");

    a.follow.pause();
    await vi.waitFor(() => expect(server.opened).toBe(2));
    server.emit("run.updated");
    server.emit("bot.updated");
    await vi.waitFor(() => expect(b.seen).toEqual(seqs(1, 2)));
    expect(a.seen).toEqual([]);

    a.follow.resume();
    // The leader posts again what a tab missed.
    await vi.waitFor(() => expect(a.seen).toEqual(seqs(1, 2)));
    expect(a.refreshes).toBe(0);
    expect(server.open).toBe(1);
    server.emit("interrupt.created");
    for (const t of [a, b]) await vi.waitFor(() => expect(t.seen).toEqual(seqs(1, 2, 3)));
  });

  it("catches up a hidden tab that missed events when it shows again", async () => {
    const { server, open } = browser();
    const a = open("a");
    await vi.waitFor(() => expect(server.open).toBe(1));
    const b = open("b");
    await settle();
    server.emit("run.updated");
    await vi.waitFor(() => expect(b.seen).toEqual(seqs(1)));

    // Hidden and frozen: the channel's messages never reach it.
    b.visible = false;
    b.frozen = true;
    server.emit("bot.updated");
    server.emit("duty.updated");
    await vi.waitFor(() => expect(a.seen).toEqual(seqs(1, 2, 3)));
    expect(b.seen).toEqual(seqs(1));

    b.visible = true;
    b.frozen = false;
    b.follow.poke(); // visibilitychange
    await vi.waitFor(() => expect(b.seen).toEqual(seqs(1, 2, 3)));
    expect(b.refreshes).toBe(0);
  });

  it("fetches the snapshot when the events it missed are older than the leader keeps", async () => {
    const { server, open } = browser();
    const a = open("a");
    await vi.waitFor(() => expect(server.open).toBe(1));
    const b = open("b");
    await settle();
    b.visible = false;
    b.frozen = true;
    for (let i = 0; i < 6; i++) server.emit("run.updated"); // the leader keeps 3
    await vi.waitFor(() => expect(a.seen).toHaveLength(6));

    b.visible = true;
    b.frozen = false;
    b.follow.poke();
    await vi.waitFor(() => expect(b.refreshes).toBe(1));
    // From the snapshot's seq on, it applies events again.
    server.emit("bot.updated");
    await vi.waitFor(() => expect(b.seen).toEqual(seqs(7)));
  });

  it("fetches the snapshot when an event shows it missed some before it", async () => {
    const { server, open } = browser();
    const a = open("a");
    await vi.waitFor(() => expect(server.open).toBe(1));
    const b = open("b");
    await settle();
    b.visible = false;
    b.frozen = true;
    server.emit("run.updated");
    await vi.waitFor(() => expect(a.seen).toEqual(seqs(1)));
    await settle();
    b.frozen = false;
    // No poke: the next event says what came before it.
    server.emit("bot.updated");
    await vi.waitFor(() => expect(b.refreshes).toBe(1));
    expect(b.seen).toEqual([]);
  });

  it("does not apply an event its snapshot already holds", async () => {
    const { server, open } = browser();
    server.emit("run.updated");
    server.emit("bot.updated");
    const a = open("a"); // its snapshot is from before both
    await vi.waitFor(() => expect(a.seen).toEqual(seqs(1, 2)));
    const b = open("b", { after: 2n }); // its snapshot holds both
    server.emit("duty.updated");
    await vi.waitFor(() => expect(b.seen).toEqual(seqs(3)));
    expect(b.refreshes).toBe(0);
  });

  it("refetches the snapshot in every tab on a reset, then follows from its seq", async () => {
    const { server, open } = browser();
    const a = open("a");
    await vi.waitFor(() => expect(server.open).toBe(1));
    const b = open("b");
    server.emit("run.updated");
    await vi.waitFor(() => expect(b.seen).toEqual(seqs(1)));

    server.reset();
    for (const t of [a, b]) await vi.waitFor(() => expect(t.refreshes).toBe(1));
    await vi.waitFor(() => expect(server.opened).toBe(2));
    server.emit("bot.updated");
    for (const t of [a, b]) await vi.waitFor(() => expect(t.seen).toEqual(seqs(1, 2)));
  });

  it("takes the lead from a leader that does not answer, once the page shows", async () => {
    const { server, locks, open } = browser();
    // A tab that holds the lock and never answers: frozen, say.
    let stuck = true;
    const held = locks.request(SHARE_NAME, {}, () => new Promise<void>(() => {}));
    held.catch(() => (stuck = false));

    const b = open("b");
    b.visible = false;
    await settle();
    // Hidden, it waits.
    expect(server.open).toBe(0);
    expect(stuck).toBe(true);

    b.visible = true;
    b.follow.poke();
    await vi.waitFor(() => expect(server.open).toBe(1));
    expect(locks.stolen).toBe(1);
    await vi.waitFor(() => expect(stuck).toBe(false));
    server.emit("run.updated");
    await vi.waitFor(() => expect(b.seen).toEqual(seqs(1)));
  });

  it("stops its stream when another tab takes the lead, and takes it back if that tab does not answer", async () => {
    const { server, locks, open } = browser();
    const a = open("a");
    await vi.waitFor(() => expect(server.open).toBe(1));
    a.visible = false;
    // Another tab takes the lock and never answers.
    locks.request(SHARE_NAME, { steal: true }, () => new Promise<void>(() => {})).catch(() => {});
    await vi.waitFor(() => expect(server.open).toBe(0));
    await settle();
    expect(server.open).toBe(0); // hidden, it waits

    a.visible = true;
    a.follow.poke();
    await vi.waitFor(() => expect(server.open).toBe(1));
    server.emit("run.updated");
    await vi.waitFor(() => expect(a.seen).toEqual(seqs(1)));
  });

  it("follows its own stream where the browser has no locks or channels", async () => {
    const { server, open } = browser();
    const a = open("a", { shared: false });
    const b = open("b", { shared: false });
    server.emit("run.updated");
    for (const t of [a, b]) await vi.waitFor(() => expect(t.seen).toEqual(seqs(1)));
    expect(server.open).toBe(2);

    a.follow.pause();
    await vi.waitFor(() => expect(server.open).toBe(1));
    server.emit("bot.updated");
    a.follow.resume();
    await vi.waitFor(() => expect(a.seen).toEqual(seqs(1, 2)));
  });

  it("posts each event to the other tabs even when the leader's own handler throws", async () => {
    const { server, open } = browser();
    const a = open("a", { throws: true });
    await vi.waitFor(() => expect(server.open).toBe(1));
    const b = open("b");
    await settle();
    server.emit("run.updated");
    server.emit("bot.updated");
    await vi.waitFor(() => expect(b.seen).toEqual(seqs(1, 2)));
    expect(a.seen).toEqual(seqs(1, 2));
    expect(b.refreshes).toBe(0);
  });

  it("tries again after the stream fails, from the last seq it applied", async () => {
    const { server, open } = browser();
    let fail = 1;
    const watch = server.watch.bind(server);
    server.watch = async function* (after, signal) {
      if (fail-- > 0) throw new Error("connection refused");
      yield* watch(after, signal);
    };
    server.emit("run.updated");
    const a = open("a");
    await vi.waitFor(() => expect(a.seen).toEqual(seqs(1)));
    expect(server.opened).toBe(1);
  });
});
