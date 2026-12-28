import { afterEach, describe, expect, it } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { create } from "@bufbuild/protobuf";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { GetServerInfoResponseSchema } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);
const words =
  "Lab mode: this is a scratch Semper in /Users/ana/.semper-lab, not your real Semper. The relay address's certificate comes from the lab's Pebble at https://localhost:14000/dir, not Let's Encrypt, and Semper trusts the lab's 3 roots beside this computer's.";

function inLab(lab: string): SemperData {
  const demo = demoData(now);
  return { ...demo, getUsage: async (...a) => ({ ...(await demo.getUsage(...a)), lab }), getServerInfo: async () => create(GetServerInfoResponseSchema, { version: "dev", lab }) };
}

function renderAt(data: SemperData, path = "/") {
  const history = createMemoryHistory({ initialEntries: [path] });
  return render(<App data={data} since={since} now={now} history={history} demo={false} />);
}

// Lab mode (DECISIONS 235): a scratch Semper says so on every screen, and the
// Usage page says what the lab changes.
describe("lab mode", () => {
  afterEach(() => window.localStorage.clear());

  it("marks the sidebar, with the daemon's words on hover", async () => {
    renderAt(inLab(words));
    const mark = await screen.findByText("Lab: a scratch Semper, not your real one.");
    expect(mark.getAttribute("title")).toBe(words);
  });

  it("shows no mark outside the lab", async () => {
    renderAt(inLab(""));
    await screen.findByRole("navigation", { name: "Agents and views" });
    expect(screen.queryByText("Lab: a scratch Semper, not your real one.")).toBeNull();
  });

  it("says what the lab changes on the Usage page", async () => {
    renderAt(inLab(words), "/settings");
    const dialog = await screen.findByRole("dialog", { name: "Settings" });
    fireEvent.click(within(dialog).getByRole("tab", { name: "Usage" }));
    expect(await within(dialog).findByText(words)).toBeTruthy();
  });
});
