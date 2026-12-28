// Semper stops under an open page (DECISIONS 325): the page says so, asks the
// desktop app to start it again, and loads everything again once it is back.
import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { render, screen, waitFor } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { WatchEventsResponseSchema } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

afterEach(() => {
  delete window.semperDesktop;
  window.localStorage.clear();
});

/** The demo behind a Semper that can stop and come back. */
function stoppable() {
  const demo = demoData(now, { clock: () => now });
  const s = { stop: () => {}, start: () => {}, snapshots: 0 };
  let gone = false;
  const data: SemperData = {
    ...demo,
    getSnapshot: (...a) => {
      s.snapshots++;
      return demo.getSnapshot(...a);
    },
    async *watchEvents(_req, options) {
      if (gone) throw new ConnectError("fetch failed", Code.Unavailable);
      yield create(WatchEventsResponseSchema, { heartbeat: true });
      await new Promise<void>((resolve, reject) => {
        s.stop = () => {
          gone = true;
          reject(new ConnectError("the stream broke", Code.Unavailable));
        };
        options?.signal?.addEventListener("abort", () => resolve());
      });
    },
  };
  s.start = () => {
    gone = false;
  };
  return { s, data };
}

describe("AliveLine", () => {
  it("says Semper stopped, asks the app to start it, and goes when it is back", async () => {
    const semperDown = vi.fn();
    window.semperDesktop = { notify: vi.fn(), onOpen: vi.fn(() => () => {}), semperDown };
    const { s, data } = stoppable();
    render(<App data={data} since={since} now={now} history={createMemoryHistory({ initialEntries: ["/"] })} demo sendHoldMs={0} />);
    await screen.findByText("Needs you");
    await new Promise((r) => setTimeout(r, 50));
    expect(screen.queryByText("Semper stopped.")).toBeNull();
    s.stop();
    expect(await screen.findByText("Semper stopped.", undefined, { timeout: 5_000 })).toBeTruthy();
    expect(screen.getByText(/^What you see is from .+\. The app is starting it again\.$/)).toBeTruthy();
    // The words are on the page a moment before the effect that asks has run.
    await waitFor(() => expect(semperDown).toHaveBeenCalledTimes(1));
    const before = s.snapshots;
    s.start();
    await waitFor(() => expect(screen.queryByText("Semper stopped.")).toBeNull(), { timeout: 8_000 });
    await waitFor(() => expect(s.snapshots).toBeGreaterThan(before));
  }, 20_000);

  it("asks the app to sign in again when the sign-in ended, once", async () => {
    const signIn = vi.fn();
    const semperDown = vi.fn();
    window.semperDesktop = { notify: vi.fn(), onOpen: vi.fn(() => () => {}), semperDown, signIn };
    const demo = demoData(now, { clock: () => now });
    const data: SemperData = {
      ...demo,
      async *watchEvents() {
        throw new ConnectError("sign in again", Code.Unauthenticated);
      },
    };
    render(<App data={data} since={since} now={now} history={createMemoryHistory({ initialEntries: ["/"] })} demo sendHoldMs={0} />);
    expect(await screen.findByText("Your sign-in to Semper ended.", undefined, { timeout: 5_000 })).toBeTruthy();
    expect(screen.getByText(/The app is signing in again/)).toBeTruthy();
    await waitFor(() => expect(signIn).toHaveBeenCalledTimes(1));
    expect(semperDown).not.toHaveBeenCalled();
  }, 20_000);
});
