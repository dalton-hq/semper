// Semper opens by itself when the person logs in (DECISIONS 327): a switch in
// Settings and, while it is off, in the setup sheet of a platform that calls Semper.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { EARLY_KEY } from "../lib/connections";
import type { LoginState } from "../lib/desktop";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

// The setup sheet it is in belongs to a platform the app does not offer yet (DECISIONS 405).
beforeEach(() => window.localStorage.setItem(EARLY_KEY, "on"));
afterEach(() => {
  delete window.semperDesktop;
  window.localStorage.clear();
});

/** A desktop app whose system answers each change as told. */
function desktop(first: LoginState | null, answer: (on: boolean) => LoginState = (on) => ({ on })) {
  const openAtLogin = {
    get: vi.fn(async () => first),
    set: vi.fn(async (on: boolean) => answer(on)),
  };
  window.semperDesktop = { notify: vi.fn(), onOpen: vi.fn(() => () => {}), openAtLogin };
  return openAtLogin;
}

async function settings() {
  render(<App data={demoData(now)} since={since} now={now} history={createMemoryHistory({ initialEntries: ["/settings"] })} demo sendHoldMs={0} />);
  return screen.findByRole("dialog", { name: "Settings" });
}

const radio = (group: HTMLElement, name: string) => within(group).getByRole("radio", { name }) as HTMLInputElement;

describe("Open Semper when you log in", () => {
  it("is off until the person turns it on, and says what each means", async () => {
    const login = desktop({ on: false });
    const dialog = await settings();
    fireEvent.click(await within(dialog).findByRole("tab", { name: "At login" }));
    const group = await within(dialog).findByRole("group", { name: "Open Semper when you log in" });
    expect(radio(group, "Off").checked).toBe(true);
    expect(within(group).getByText("After a restart, agents cannot reach Semper until you open it.")).toBeTruthy();
    fireEvent.click(radio(group, "On"));
    await waitFor(() => expect(radio(group, "On").checked).toBe(true));
    expect(login.set).toHaveBeenCalledWith(true);
    expect(within(group).getByText("Semper starts in the menu bar, with no window, so your agents can reach it.")).toBeTruthy();
  });

  it("says what is left to do when macOS waits for an OK", async () => {
    desktop({ on: false }, () => ({ on: true, note: "needs_ok" }));
    const dialog = await settings();
    fireEvent.click(await within(dialog).findByRole("tab", { name: "At login" }));
    const group = await within(dialog).findByRole("group", { name: "Open Semper when you log in" });
    fireEvent.click(radio(group, "On"));
    expect(await within(group).findByText("Your computer still blocks it. Allow Semper in System Settings, General, Login Items.")).toBeTruthy();
  });

  it("says so when the system refused", async () => {
    desktop({ on: false }, () => ({ on: false, note: "refused" }));
    const dialog = await settings();
    fireEvent.click(await within(dialog).findByRole("tab", { name: "At login" }));
    const group = await within(dialog).findByRole("group", { name: "Open Semper when you log in" });
    fireEvent.click(radio(group, "On"));
    expect((await within(group).findByRole("alert")).textContent).toBe("Your computer did not take the change. Add or remove Semper in System Settings, General, Login Items.");
    expect(radio(group, "Off").checked).toBe(true);
  });

  it("asks to move Semper to Applications first", async () => {
    desktop({ on: false, note: "move_first" });
    const dialog = await settings();
    fireEvent.click(await within(dialog).findByRole("tab", { name: "At login" }));
    const group = await within(dialog).findByRole("group", { name: "Open Semper when you log in" });
    expect(within(group).getByText("Move Semper to the Applications folder and open it from there first.")).toBeTruthy();
    expect(radio(group, "On").disabled).toBe(true);
  });

  it("is not there in a browser, nor where the app cannot do it", async () => {
    const dialog = await settings();
    expect(within(dialog).queryByRole("tab", { name: "At login" })).toBeNull();
  });

  it("is not there when the app says it has none", async () => {
    const login = desktop(null);
    const dialog = await settings();
    await waitFor(() => expect(login.get).toHaveBeenCalled());
    expect(within(dialog).queryByRole("tab", { name: "At login" })).toBeNull();
  });

  it("is offered where a platform is set up, and says so once it is on", async () => {
    const login = desktop({ on: false });
    const dialog = await settings();
    const row = await within(dialog).findByRole("listitem", { name: "Meta Muse" });
    fireEvent.click(await within(row).findByRole("button", { name: "Set up" }));
    const sheet = await within(dialog).findByRole("region", { name: "Meta Muse setup" });
    expect(await within(sheet).findByText(/^Agents reach Semper only while it runs and this computer is awake\./)).toBeTruthy();
    fireEvent.click(within(sheet).getByRole("button", { name: "Open Semper when I log in" }));
    expect(await within(sheet).findByText(/It opens by itself when you log in\.$/)).toBeTruthy();
    expect(login.set).toHaveBeenCalledWith(true);
  });

  it("names no switch in a browser, only the fact", async () => {
    const dialog = await settings();
    const row = await within(dialog).findByRole("listitem", { name: "Meta Muse" });
    fireEvent.click(await within(row).findByRole("button", { name: "Set up" }));
    const sheet = await within(dialog).findByRole("region", { name: "Meta Muse setup" });
    expect(await within(sheet).findByText(/^Agents reach Semper only while it runs/)).toBeTruthy();
    expect(within(sheet).queryByRole("button", { name: "Open Semper when I log in" })).toBeNull();
  });
});
