// A platform Semper does not read now (DECISIONS 321): its agents stop
// looking live everywhere, and what they asked before never counts as yours.
import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { BotHealth, GetSnapshotResponseSchema } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { today, ts, yesterday } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

afterEach(() => window.localStorage.clear());

/** The demo with a platform disconnected here, Hermes unless told, as the daemon tells it. */
function away(over: Partial<SemperData> = {}, platform = "hermes") {
  const demo = demoData(now, { clock: () => now, everyAsk: true });
  const dismissInterrupt = vi.fn(demo.dismissInterrupt);
  const data: SemperData = {
    ...demo,
    dismissInterrupt,
    getSnapshot: async (...a) => {
      const s = await demo.getSnapshot(...a);
      return create(GetSnapshotResponseSchema, {
        ...s,
        bots: s.bots.map((b) => (b.provider === platform && !b.gone ? { ...b, health: BotHealth.NOT_CONNECTED, running: false, openRunId: "" } : b)),
        providers: s.providers.map((p) => (p.provider === platform ? { ...p, credentialSource: "", lastOkAt: ts(yesterday(14, 5)) } : p)),
      });
    },
    ...over,
  };
  return { data, dismissInterrupt };
}

function open(path: string, data: SemperData) {
  return render(<App data={data} since={since} now={now} history={createMemoryHistory({ initialEntries: [path] })} demo sendHoldMs={0} />);
}

describe("with Hermes not connected", () => {
  it("the Inbox counts none of its asks, and keeps them in one quiet card", async () => {
    const { data } = away();
    open("/", data);
    const card = (await screen.findByText("Hermes is not connected")).closest("li") as HTMLElement;
    expect(card.textContent).toMatch(/\d+ things waited for you when Semper last read it, 14:05 yesterday\. They may be settled already\./);
    expect(screen.queryByText("Publish the weekly changelog post to the company page?")).toBeNull();
    fireEvent.click(within(card).getByRole("button", { name: "Show them" }));
    expect(within(card).getAllByRole("link").some((l) => l.textContent?.includes("Publish the weekly changelog post"))).toBe(true);
    expect(within(card).queryByRole("button", { name: /Approve|Deny/ })).toBeNull();
  });

  it("its thread names no next run: what Semper last read may be long over", async () => {
    const key = "claude:demo-builder"; // its nightly build has a next time in the demo
    const { data } = away({}, "claude");
    const live = open(`/agent/${key}`, demoData(now, { clock: () => now, everyAsk: true }));
    expect(await screen.findByText(/^Next: /)).toBeTruthy();
    live.unmount();
    open(`/agent/${key}`, data);
    expect((await screen.findAllByText(/Semper is not connected to Claude/)).length).toBeGreaterThan(0);
    expect(screen.queryByText(/^Next: /)).toBeNull();
  });

  it("Dismiss them clears each one, once", async () => {
    const { data, dismissInterrupt } = away();
    open("/", data);
    const card = (await screen.findByText("Hermes is not connected")).closest("li") as HTMLElement;
    fireEvent.click(within(card).getByRole("button", { name: "Show them" }));
    const n = within(card).getAllByRole("link").length;
    fireEvent.click(within(card).getByRole("button", { name: "Dismiss them" }));
    await waitFor(() => expect(dismissInterrupt).toHaveBeenCalledTimes(n));
    await waitFor(() => expect(screen.queryByText("Hermes is not connected")).toBeNull());
  });

  it("Connect opens Settings at the connections", async () => {
    const { data } = away();
    open("/", data);
    fireEvent.click(await screen.findByRole("button", { name: "Connect Hermes" }));
    expect(await screen.findByRole("dialog", { name: /Settings/ })).toBeTruthy();
  });

  it("the sidebar has none of its agents in Active or Agents: they are folded under Not connected", async () => {
    const { data } = away();
    open("/", data);
    const list = await screen.findByRole("list", { name: "Not connected", hidden: true });
    const nav = screen.getByRole("navigation", { name: "Agents and views" });
    expect(within(nav).getByText(/^Not connected \(\d+\)$/)).toBeTruthy();
    expect(within(nav).queryByRole("list", { name: "Agents" })?.textContent ?? "").not.toContain("social");
    expect(within(nav).queryByRole("list", { name: "Active" })?.textContent ?? "").not.toContain("social");
    expect(within(nav).getAllByRole("list", { name: "Not connected", hidden: true })[0]?.textContent).toContain("social");
    expect(list).toBeTruthy();
  });

  it("a thread keeps what was said, and says why it has no message box", async () => {
    const { data } = away();
    const { container } = open("/agent/hermes:demo-social", data);
    expect(await screen.findByText(/^Semper is not connected to Hermes, so you cannot message social from here\. Semper last read it 14:05 yesterday\./)).toBeTruthy();
    expect(container.querySelector(".topbar-state")?.textContent).toBe("not connected");
    const main = screen.getByRole("main");
    expect(within(main).queryByRole("textbox")).toBeNull();
    expect(within(main).queryByRole("button", { name: /Approve|Deny|Stop|Suggest tasks|Keep going/ })).toBeNull();
  });
});
