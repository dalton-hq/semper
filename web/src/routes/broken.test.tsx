import { afterEach, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import type { SemperData } from "../lib/data";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

afterEach(() => vi.restoreAllMocks());

it("keeps the sidebar when a page breaks, says what happened and gets you out", async () => {
  vi.spyOn(console, "error").mockImplementation(() => {});
  vi.spyOn(console, "warn").mockImplementation(() => {});
  // A run no version of Semper sends: its page cannot be drawn.
  const getRun = vi.fn().mockResolvedValue({ run: { id: "run_1" }, get messages() { throw new Error("no messages in it"); } });
  const history = createMemoryHistory({ initialEntries: ["/run/run_1"] });
  render(<App data={{ ...demoData(now), getRun } as SemperData} since={since} now={now} history={history} demo />);

  const said = await screen.findByText(/This page stopped working\. Nothing is lost/);
  expect(said).toBeTruthy();
  expect(screen.getByText(/What went wrong: .+/)).toBeTruthy();
  expect(screen.queryByText("Something went wrong!")).toBeNull();
  expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
  // The sidebar is still there, and the Inbox opens.
  expect(screen.getByRole("list", { name: "Saved groups" })).toBeTruthy();
  fireEvent.click(screen.getByRole("link", { name: "Go to the Inbox" }));
  expect(await screen.findByRole("heading", { level: 1, name: /Inbox/ })).toBeTruthy();
});
