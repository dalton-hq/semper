import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { Code, ConnectError } from "@connectrpc/connect";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import type { SemperData } from "../lib/data";
import { CHECK_NOTE, CHECK_OFF_NOTE, INSTALL_COMMAND, LICENSES_NOTE, LICENSES_PATH, OWNERS_NOTE, RELEASE_PAGE } from "../lib/version";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

function renderAt(path: string, data: SemperData) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return render(<App data={data} since={since} now={now} history={history} demo />);
}

async function openVersion(data: SemperData) {
  renderAt("/settings", data);
  const dialog = await screen.findByRole("dialog", { name: "Settings" });
  fireEvent.click(within(dialog).getByRole("tab", { name: "Version" }));
  await within(dialog).findByText(/^Semper 0\.1\.0$/);
  return dialog;
}

describe("A newer Semper (DECISIONS 157)", () => {
  afterEach(() => window.localStorage.clear());

  it("Settings says this version, the newer one with its name, and links the releases page", async () => {
    const dialog = await openVersion(demoData(now, { newerRelease: true }));
    expect(within(dialog).getByText("Semper 0.1.1 is out.")).toBeTruthy();
    expect(within(dialog).getByText("Semper 0.1.1: a calmer Inbox")).toBeTruthy();
    const link = within(dialog).getByRole("link", { name: "Download it from GitHub" });
    expect(link.getAttribute("href")).toBe(RELEASE_PAGE);
    // A new window: the browser's tab, and the Mac app hands it to the browser (setWindowOpenHandler).
    expect(link.getAttribute("target")).toBe("_blank");
    const group = within(dialog).getByRole("group", { name: "Check for new versions" });
    expect((within(group).getByRole("radio", { name: "On" }) as HTMLInputElement).checked).toBe(true);
    expect(within(group).getByText(CHECK_NOTE)).toBeTruthy();
  });

  it("the Mac app shows the line that updates it, under the download", async () => {
    const dialog = await openVersion(demoData(now, { newerRelease: true }));
    expect(within(dialog).getByText("Or run this in a terminal:")).toBeTruthy();
    expect(within(dialog).getByText(INSTALL_COMMAND).tagName).toBe("CODE");
  });

  it("a Semper from Homebrew says Homebrew's line, and no download", async () => {
    const demo = demoData(now, { newerRelease: true });
    const getVersionStatus: SemperData["getVersionStatus"] = async (req, opts) => {
      const r = await demo.getVersionStatus(req, opts);
      r.status!.updateCommand = "brew upgrade semper";
      return r;
    };
    const dialog = await openVersion({ ...demo, getVersionStatus });
    expect(within(dialog).getByText("To update, run this in a terminal:")).toBeTruthy();
    expect(within(dialog).getByText("brew upgrade semper").tagName).toBe("CODE");
    expect(within(dialog).queryByRole("link", { name: "Download it from GitHub" })).toBeNull();
    expect(within(dialog).getByRole("link", { name: "See it on GitHub" }).getAttribute("href")).toBe(RELEASE_PAGE);
  });

  it("the switch turns the check off in Semper, and nothing newer shows while off", async () => {
    const demo = demoData(now, { newerRelease: true });
    const setVersionCheck = vi.fn(demo.setVersionCheck);
    const dialog = await openVersion({ ...demo, setVersionCheck });
    const group = within(dialog).getByRole("group", { name: "Check for new versions" });
    fireEvent.click(within(group).getByRole("radio", { name: "Off" }));
    await waitFor(() => expect(setVersionCheck).toHaveBeenCalledWith({ enabled: false }));
    expect(await within(group).findByText(CHECK_OFF_NOTE)).toBeTruthy();
    await waitFor(() => expect(within(dialog).queryByText("Semper 0.1.1 is out.")).toBeNull());
    expect(screen.queryByRole("link", { name: "Semper 0.1.1 is out" })).toBeNull();
  });

  it("a switch Semper could not keep says why and stays as it was", async () => {
    const demo = demoData(now, { newerRelease: true });
    const setVersionCheck = vi.fn().mockRejectedValue(new ConnectError("write config: disk full", Code.Internal));
    const dialog = await openVersion({ ...demo, setVersionCheck });
    const group = within(dialog).getByRole("group", { name: "Check for new versions" });
    fireEvent.click(within(group).getByRole("radio", { name: "Off" }));
    expect((await within(group).findByRole("alert")).textContent).toBe("Semper could not keep this setting: write config: disk full");
    expect((within(group).getByRole("radio", { name: "On" }) as HTMLInputElement).checked).toBe(true);
  });

  it("the demo says it does not check", async () => {
    const dialog = await openVersion(demoData(now));
    expect(within(dialog).getByText("The demo does not check for new versions.")).toBeTruthy();
    expect(within(dialog).queryByRole("link", { name: "Download it from GitHub" })).toBeNull();
  });

  it("links the open-source licenses, which Semper itself serves (DECISIONS 161)", async () => {
    const dialog = await openVersion(demoData(now));
    const link = within(dialog).getByRole("link", { name: "Open-source licenses" });
    expect(link.getAttribute("href")).toBe(LICENSES_PATH);
    expect(LICENSES_PATH).toBe("/licenses.txt");
    // A new tab in the browser; the desktop app hands it to the browser, as with the releases page.
    expect(link.getAttribute("target")).toBe("_blank");
    expect(link.getAttribute("rel")).toContain("noreferrer");
    expect(within(dialog).getByText(LICENSES_NOTE)).toBeTruthy();
  });

  it("says other makers' names and logos are theirs (DECISIONS 394)", async () => {
    const dialog = await openVersion(demoData(now));
    expect(within(dialog).getByText(OWNERS_NOTE)).toBeTruthy();
    expect(OWNERS_NOTE).toContain("not affiliated with or endorsed by them");
  });

  it("links the licenses even when Semper cannot say its version", async () => {
    const demo = demoData(now);
    renderAt("/settings", { ...demo, getVersionStatus: vi.fn().mockRejectedValue(new ConnectError("down", Code.Unavailable)) });
    const dialog = await screen.findByRole("dialog", { name: "Settings" });
    fireEvent.click(within(dialog).getByRole("tab", { name: "Version" }));
    // The app retries a failed read once, after react-query's 1 s pause: wait past it.
    expect(await within(dialog).findByText("Semper could not say its version just now.", {}, { timeout: 4000 })).toBeTruthy();
    expect(within(dialog).getByRole("link", { name: "Open-source licenses" }).getAttribute("href")).toBe(LICENSES_PATH);
  });

  it("the sidebar has one quiet row while a newer one is out, leading to the releases page", async () => {
    renderAt("/", demoData(now, { newerRelease: true }));
    const nav = await screen.findByRole("navigation", { name: "Agents and views" });
    const row = await within(nav).findByRole("link", { name: "Semper 0.1.1 is out" });
    expect(row.getAttribute("href")).toBe(RELEASE_PAGE);
    expect(row.getAttribute("target")).toBe("_blank");
    expect(row.getAttribute("rel")).toContain("noreferrer");
    expect(row.getAttribute("title")).toBe("See it on GitHub. Settings, Version says how to update.");
    // Information, not something that needs you: no light, no count, no needs-you hue.
    expect(row.className).toBe("sb-version");
    expect(row.querySelector(".light-slot, .count")).toBeNull();
  });

  it("the sidebar says nothing when no newer one is out", async () => {
    renderAt("/", demoData(now));
    const nav = await screen.findByRole("navigation", { name: "Agents and views" });
    await within(nav).findByRole("list", { name: "Agents" });
    expect(within(nav).queryByText(/is out$/)).toBeNull();
  });
});
