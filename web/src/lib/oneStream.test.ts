import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { Channels, Locks } from "../test/tabs";
import { ANSWER_MS, oneStream } from "./oneStream";

// Many tabs, one stream: a browser allows 6 connections to
// Semper, and a stream in each tab made the next tab hang.

const enc = new TextEncoder();
const dec = new TextDecoder();

/** A feed whose every message is the whole state, as WatchConnectionRequests: a new stream starts with it. */
class Feed {
  open = 0;
  asked = 0;
  refuses = false;
  private state = "none";
  private say = new Set<(m: string) => void>();

  set(state: string) {
    this.state = state;
    for (const s of [...this.say]) s(state);
  }

  follow = (signal: AbortSignal, say: (m: string) => void): Promise<void> => {
    this.asked++;
    if (this.refuses) return Promise.resolve();
    this.open++;
    this.say.add(say);
    say(this.state);
    return new Promise((done) =>
      signal.addEventListener("abort", () => {
        this.open--;
        this.say.delete(say);
        done();
      }),
    );
  };
}

function browser(feed: Feed, shares = true) {
  const channels = new Channels();
  const locks = new Locks();
  return {
    locks,
    tab(shows = false) {
      const t = { sees: [] as string[], frozen: false, shows, page: new EventTarget(), close: () => {} };
      t.close = oneStream<string>({
        name: "test",
        follow: feed.follow,
        pack: (m) => enc.encode(m),
        unpack: (b) => dec.decode(b),
        take: (m) => void t.sees.push(m),
        page: t.page,
        env: { visible: () => t.shows, ...(shares ? { locks, openChannel: channels.opener(() => t.frozen) } : {}) },
      });
      return t;
    },
  };
}

const settle = () => vi.advanceTimersByTimeAsync(5);

describe("one stream for all tabs", () => {
  beforeEach(() => void vi.useFakeTimers());
  afterEach(() => void vi.useRealTimers());

  it("holds one stream for eight tabs, and each sees every change", async () => {
    const feed = new Feed();
    const b = browser(feed);
    const tabs = Array.from({ length: 8 }, () => b.tab());
    await settle();
    expect(feed.open).toBe(1);
    feed.set("claude asks");
    await settle();
    for (const t of tabs) expect(t.sees.at(-1)).toBe("claude asks");
    const late = b.tab(); // a tab opened later sees what is so now
    await settle();
    expect(late.sees).toEqual(["claude asks"]);
    expect(feed.open).toBe(1);
  });

  it("goes on in another tab when the one that held it closes or is kept for Back", async () => {
    const feed = new Feed();
    const b = browser(feed);
    const [first, second, third] = [b.tab(), b.tab(), b.tab()];
    await settle();
    first.close();
    await settle();
    expect(feed.open).toBe(1);
    second.page.dispatchEvent(new Event("pagehide"));
    await settle();
    expect(feed.open).toBe(1);
    feed.set("dots asks");
    await settle();
    expect(third.sees.at(-1)).toBe("dots asks");
    expect(first.sees.at(-1)).toBe("none");
    expect(second.sees.at(-1)).toBe("none");
    second.page.dispatchEvent(new Event("pageshow")); // Back: it is told what it missed
    await settle();
    expect(second.sees.at(-1)).toBe("dots asks");
    third.close();
    second.close();
    await settle();
    expect(feed.open).toBe(0);
  });

  it("takes over from a tab the browser put to sleep, once this one shows", async () => {
    const feed = new Feed();
    const b = browser(feed);
    const asleep = b.tab();
    await settle();
    asleep.frozen = true;
    const t = b.tab();
    await vi.advanceTimersByTimeAsync(ANSWER_MS * 2);
    expect(t.sees).toEqual([]); // hidden: nobody looks at it
    t.shows = true;
    t.page.dispatchEvent(new Event("visibilitychange"));
    await vi.advanceTimersByTimeAsync(ANSWER_MS + 5);
    expect(t.sees).toEqual(["none"]);
    expect(b.locks.stolen).toBe(1);
    expect(feed.open).toBe(1); // the one that lost it let its stream go
  });

  it("takes over from a sleeping tab when it opens in front, which is no change to visible", async () => {
    const feed = new Feed();
    const b = browser(feed);
    const asleep = b.tab();
    await settle();
    asleep.frozen = true;
    const t = b.tab(true);
    await vi.advanceTimersByTimeAsync(ANSWER_MS + 5);
    expect(t.sees).toEqual(["none"]);
    expect(b.locks.stolen).toBe(1);
    expect(feed.open).toBe(1);
  });

  it("opens in front beside a tab that answers, and leaves it the stream", async () => {
    const feed = new Feed();
    const b = browser(feed);
    b.tab(true);
    const t = b.tab(true);
    await vi.advanceTimersByTimeAsync(ANSWER_MS * 2);
    expect(t.sees.at(-1)).toBe("none");
    expect(b.locks.stolen).toBe(0);
    expect(feed.asked).toBe(1);
  });

  it("does not take over from a tab that answers", async () => {
    const feed = new Feed();
    const b = browser(feed);
    b.tab();
    const t = b.tab();
    await settle();
    t.shows = true;
    t.page.dispatchEvent(new Event("visibilitychange"));
    await vi.advanceTimersByTimeAsync(ANSWER_MS * 2);
    expect(b.locks.stolen).toBe(0);
    expect(feed.open).toBe(1);
  });

  it("asks once in each tab when Semper has no such feed, and then never again", async () => {
    const feed = new Feed();
    feed.refuses = true;
    const b = browser(feed);
    const tabs = [b.tab(), b.tab()];
    await settle();
    for (const t of tabs) {
      t.shows = true;
      t.page.dispatchEvent(new Event("visibilitychange"));
    }
    await vi.advanceTimersByTimeAsync(ANSWER_MS * 3);
    expect(feed.asked).toBe(2);
  });

  it("follows by itself in a browser that cannot share", async () => {
    const feed = new Feed();
    const b = browser(feed, false);
    const tabs = [b.tab(), b.tab()];
    feed.set("muse asks");
    expect(feed.open).toBe(2);
    for (const t of tabs) expect(t.sees.at(-1)).toBe("muse asks");
    for (const t of tabs) t.close();
    expect(feed.open).toBe(0);
  });
});
