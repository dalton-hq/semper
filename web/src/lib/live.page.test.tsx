import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { render, waitFor } from "@testing-library/react";
import { demoData } from "../demo/snapshot";
import { WatchEventsResponseSchema, type WatchEventsResponse } from "../gen/semper/v1/semper_pb";
import { SemperProvider, type SemperData } from "./data";
import { useLiveUpdates } from "./live";
import { browserEnv } from "./liveShare";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

function Live() {
  useLiveUpdates({ onSend: () => {}, onAction: () => {} });
  return null;
}

/** The demo, counting the WatchEvents streams open and the snapshots read. */
function counting() {
  const demo = demoData(now);
  const c = { open: 0, opened: 0, afters: [] as bigint[], snapshots: 0 };
  const data: SemperData = {
    ...demo,
    async getSnapshot(req, opts) {
      c.snapshots++;
      return demo.getSnapshot(req, opts);
    },
    async *watchEvents(req, options): AsyncGenerator<WatchEventsResponse> {
      c.open++;
      c.opened++;
      c.afters.push(req.afterSeq ?? 0n);
      try {
        yield create(WatchEventsResponseSchema, { heartbeat: true });
        await new Promise<void>((resolve) => options?.signal?.addEventListener("abort", () => resolve()));
      } finally {
        c.open--;
      }
    },
  };
  return { data, c };
}

function pageTransition(type: "pagehide" | "pageshow", persisted: boolean): Event {
  const e = new Event(type);
  Object.defineProperty(e, "persisted", { value: persisted });
  return e;
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("useLiveUpdates and the page's life", () => {
  it("closes the stream on pagehide, so a page kept for Back holds no connection", async () => {
    const { data, c } = counting();
    render(
      <SemperProvider data={data} since={since}>
        <Live />
      </SemperProvider>,
    );
    await waitFor(() => expect(c.open).toBe(1));
    window.dispatchEvent(pageTransition("pagehide", true));
    await waitFor(() => expect(c.open).toBe(0));
  });

  it("opens it again when Back shows the page from the cache, from the last seq it applied", async () => {
    const { data, c } = counting();
    render(
      <SemperProvider data={data} since={since}>
        <Live />
      </SemperProvider>,
    );
    await waitFor(() => expect(c.open).toBe(1));
    window.dispatchEvent(pageTransition("pagehide", true));
    await waitFor(() => expect(c.open).toBe(0));
    window.dispatchEvent(pageTransition("pageshow", true));
    await waitFor(() => expect(c.open).toBe(1));
    expect(c.opened).toBe(2);
    expect(c.afters[1]).toBe(c.afters[0]);
    // A first load's pageshow opens nothing more.
    window.dispatchEvent(pageTransition("pageshow", false));
    await new Promise((r) => setTimeout(r, 20));
    expect(c.opened).toBe(2);
  });

  it("follows its own stream on the demo source: each tab's made-up night is its own", async () => {
    const request = vi.fn(() => new Promise<void>(() => {}));
    vi.stubGlobal("navigator", { locks: { request } });
    vi.stubGlobal(
      "BroadcastChannel",
      class {
        onmessage = null;
        postMessage() {}
        close() {}
      },
    );
    const { data, c } = counting();
    render(
      <SemperProvider data={data} since={since} demo>
        <Live />
      </SemperProvider>,
    );
    await waitFor(() => expect(c.open).toBe(1));
    expect(request).not.toHaveBeenCalled();
  });

  it("shares the daemon's stream between tabs where the browser can", async () => {
    const request = vi.fn(() => new Promise<void>(() => {}));
    vi.stubGlobal("navigator", { locks: { request } });
    vi.stubGlobal(
      "BroadcastChannel",
      class {
        onmessage = null;
        postMessage() {}
        close() {}
      },
    );
    const { data } = counting();
    render(
      <SemperProvider data={data} since={since}>
        <Live />
      </SemperProvider>,
    );
    await waitFor(() => expect(request).toHaveBeenCalledWith("semper.events.v1", expect.anything(), expect.any(Function)));
  });

  it("closes the stream when the app unmounts", async () => {
    const { data, c } = counting();
    const view = render(
      <SemperProvider data={data} since={since}>
        <Live />
      </SemperProvider>,
    );
    await waitFor(() => expect(c.open).toBe(1));
    view.unmount();
    await waitFor(() => expect(c.open).toBe(0));
    window.dispatchEvent(pageTransition("pageshow", true));
    await new Promise((r) => setTimeout(r, 20));
    expect(c.open).toBe(0);
  });
});

describe("browserEnv", () => {
  it("shares one stream where the browser has Web Locks and BroadcastChannel", () => {
    const request = vi.fn(() => Promise.resolve());
    vi.stubGlobal("navigator", { locks: { request } });
    const posted: unknown[] = [];
    class Channel {
      onmessage: ((e: { data: unknown }) => void) | null = null;
      constructor(readonly name: string) {}
      postMessage(m: unknown) {
        posted.push(m);
      }
      close() {}
    }
    vi.stubGlobal("BroadcastChannel", Channel);
    const env = browserEnv();
    expect(env.locks).toBeDefined();
    const got: unknown[] = [];
    const ch = env.openChannel?.("semper.events.v1", (m) => got.push(m));
    ch?.post({ kind: "hello" });
    expect(posted).toEqual([{ kind: "hello" }]);
  });

  it("follows a stream per tab without them", () => {
    vi.stubGlobal("navigator", {});
    vi.stubGlobal("BroadcastChannel", undefined);
    const env = browserEnv();
    expect(env.locks).toBeUndefined();
    expect(env.openChannel).toBeUndefined();
  });
});
