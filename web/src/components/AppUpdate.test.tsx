// The desktop app updates itself (DECISIONS 406): the page hands it the version
// the daemon heard of, shows where it stands, and passes the person's click on.
import { afterEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { Code, ConnectError } from "@connectrpc/connect";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { App } from "../App";
import { CheckVersionResponseSchema, GetVersionStatusResponseSchema, NewReleaseSchema, VersionStatusSchema } from "../gen/semper/v1/semper_pb";
import { demoData } from "../demo/snapshot";
import type { SemperData } from "../lib/data";
import type { AppUpdate, UpdateBridge } from "../lib/desktop";
import { CHECK_APP_NOTE, CHECK_NOTE, INSTALL_COMMAND } from "../lib/version";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

afterEach(() => {
  delete window.semperDesktop;
  window.localStorage.clear();
});

/** The desktop app, as the page sees it. */
function desktopApp(first: AppUpdate | null) {
  let state = first;
  const hear = new Set<(s: AppUpdate) => void>();
  const update = {
    get: vi.fn(async () => state),
    look: vi.fn(async () => state),
    retry: vi.fn(async () => state),
    restart: vi.fn(async () => state),
    onChange: (l: (s: AppUpdate) => void) => {
      hear.add(l);
      return () => hear.delete(l);
    },
  } satisfies UpdateBridge;
  window.semperDesktop = { notify: vi.fn(), onOpen: vi.fn(() => () => {}), update };
  const say = (s: AppUpdate) =>
    act(() => {
      state = s;
      hear.forEach((l) => l(s));
    });
  return { update, say };
}

function show(path: string, data: SemperData) {
  return render(<App data={data} since={since} now={now} history={createMemoryHistory({ initialEntries: [path] })} demo />);
}

async function openVersion(data: SemperData) {
  show("/settings", data);
  const dialog = await screen.findByRole("dialog", { name: "Settings" });
  fireEvent.click(within(dialog).getByRole("tab", { name: "Version" }));
  await within(dialog).findByText(/^Semper 0\.1\.0$/);
  return dialog;
}

const sidebar = () => screen.findByRole("navigation", { name: "Agents and views" });

describe("the desktop app updates itself", () => {
  it("is handed the newer version, and the sidebar speaks when it is ready", async () => {
    const { update, say } = desktopApp({ step: "idle" });
    show("/", demoData(now, { newerRelease: true }));
    const nav = await sidebar();
    await waitFor(() => expect(update.look).toHaveBeenCalledWith("0.1.1"));
    say({ step: "downloading", version: "0.1.1", part: 0.3 });
    expect(within(nav).queryByText(/Semper 0\.1\.1/)).toBeNull();
    say({ step: "ready", version: "0.1.1" });
    const row = await within(nav).findByRole("button", { name: "Semper 0.1.1 is ready. Restart to update" });
    expect(row.className).toBe("sb-version");
    expect(update.restart).not.toHaveBeenCalled();
    fireEvent.click(row);
    expect(update.restart).toHaveBeenCalledTimes(1);
    say({ step: "restarting", version: "0.1.1" });
    expect((await within(nav).findByRole("button", { name: "Restarting into Semper 0.1.1" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("is handed nothing while the check is off", async () => {
    const { update } = desktopApp({ step: "idle" });
    const demo = demoData(now, { newerRelease: true });
    await demo.setVersionCheck({ enabled: false });
    show("/", demo);
    await within(await sidebar()).findByRole("list", { name: "Agents" });
    expect(update.look).not.toHaveBeenCalled();
  });

  it("Settings shows how far it is and restarts on a click, with no line for a terminal", async () => {
    const { update, say } = desktopApp({ step: "downloading", version: "0.1.1", part: 0.42 });
    const dialog = await openVersion(demoData(now, { newerRelease: true }));
    expect(await within(dialog).findByText("Semper 0.1.1 is out. Getting it: 42%.")).toBeTruthy();
    expect(within(dialog).queryByText(INSTALL_COMMAND)).toBeNull();
    expect(within(dialog).getByRole("link", { name: "What is new" })).toBeTruthy();
    expect(within(dialog).getByText(CHECK_APP_NOTE)).toBeTruthy();
    say({ step: "ready", version: "0.1.1" });
    fireEvent.click(await within(dialog).findByRole("button", { name: "Restart to update" }));
    expect(update.restart).toHaveBeenCalledTimes(1);
  });

  it("a failed one says why, tries again on a click, and shows the ways by hand", async () => {
    const { update } = desktopApp({ step: "failed", version: "0.1.1", reason: "Semper could not reach GitHub." });
    const dialog = await openVersion(demoData(now, { newerRelease: true }));
    expect(await within(dialog).findByText("This app could not update itself. Semper could not reach GitHub.")).toBeTruthy();
    expect(within(dialog).getByText(INSTALL_COMMAND)).toBeTruthy();
    expect(within(dialog).getByRole("link", { name: "Download it from GitHub" })).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Try again" }));
    expect(update.retry).toHaveBeenCalledTimes(1);
  });

  it("an app that does not update itself shows what a browser shows", async () => {
    desktopApp(null);
    const dialog = await openVersion(demoData(now, { newerRelease: true }));
    expect(within(dialog).getByText("Semper 0.1.1 is out.")).toBeTruthy();
    expect(within(dialog).getByText(INSTALL_COMMAND)).toBeTruthy();
    expect(within(dialog).getByText(CHECK_NOTE)).toBeTruthy();
    expect(within(dialog).queryByRole("button", { name: "Restart to update" })).toBeNull();
  });
});

describe("Check now", () => {
  const current = { version: "0.1.0", releaseBuild: true, checkEnabled: true, checkedAt: timestampFromDate(new Date(now.getTime() - 20 * 3_600_000)) };
  const asked = (checkVersion: SemperData["checkVersion"]): SemperData => ({
    ...demoData(now),
    getVersionStatus: async () => create(GetVersionStatusResponseSchema, { status: create(VersionStatusSchema, current) }),
    checkVersion,
  });

  it("asks at once and says what is new", async () => {
    const checkVersion = vi.fn(async () =>
      create(CheckVersionResponseSchema, { status: create(VersionStatusSchema, { ...current, newer: create(NewReleaseSchema, { version: "0.1.1" }) }) }),
    );
    const dialog = await openVersion(asked(checkVersion));
    fireEvent.click(await within(dialog).findByRole("button", { name: "Check now" }));
    expect(await within(dialog).findByText("Semper 0.1.1 is out.")).toBeTruthy();
    expect(checkVersion).toHaveBeenCalledTimes(1);
  });

  it("says when GitHub did not answer", async () => {
    const words = "GitHub did not answer. Check your connection, then try again.";
    const dialog = await openVersion(asked(vi.fn().mockRejectedValue(new ConnectError(words, Code.Unavailable))));
    fireEvent.click(await within(dialog).findByRole("button", { name: "Check now" }));
    expect((await within(dialog).findByRole("alert")).textContent).toBe(words);
  });

  it("is not offered in a Semper that never checks", async () => {
    const dialog = await openVersion(demoData(now));
    expect(within(dialog).queryByRole("button", { name: "Check now" })).toBeNull();
  });
});
