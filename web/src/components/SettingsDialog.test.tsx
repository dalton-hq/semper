import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { ConnectError, Code } from "@connectrpc/connect";
import {
  AllowProviderAgainResponseSchema,
  ConnectProviderResponseSchema,
  DisconnectProviderResponseSchema,
  GetProviderStatusResponseSchema,
  GetServerInfoResponseSchema,
  GetSiteIconsResponseSchema,
  ProviderStopSchema,
  RetryProviderResponseSchema,
  SetSiteIconsResponseSchema,
  type ProviderStatus,
} from "../gen/semper/v1/semper_pb";
import { EARLY_KEY } from "../lib/connections";
import type { SemperData } from "../lib/data";
import { ProviderHealth, bot, provider, snapshot, today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

function renderAt(path: string, data: SemperData = demoData(now)) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return { history, ...render(<App data={data} since={since} now={now} history={history} demo />) };
}

/** The demo before Hermes and Claude are connected. */
function unset(): SemperData {
  return demoData(now, { notConnected: ["hermes", "claude"] });
}

/** Opens Connections' More platforms, where the platforms after the first four fold while not in use (DECISIONS 280). */
async function openMore() {
  fireEvent.click(await screen.findByRole("button", { name: /^More platforms/ }));
}

async function openFromSidebar() {
  await screen.findByRole("list", { name: "Agents" });
  const button = screen.getByRole("button", { name: /^Settings/ });
  button.focus();
  fireEvent.click(button);
  return { button, dialog: await screen.findByRole("dialog", { name: "Settings" }) };
}

describe("Settings window", () => {
  afterEach(() => window.localStorage.clear());

  it("opens from the sidebar over the current view, with focus inside", async () => {
    renderAt("/agent/claude:demo-blog");
    const { dialog } = await openFromSidebar();
    expect(dialog.getAttribute("aria-modal")).toBe("true");
    expect(dialog.contains(document.activeElement)).toBe(true);
    // The thread is still there under it.
    expect(screen.getByRole("heading", { level: 1, name: "blog" })).toBeTruthy();
  });

  it("closes on Escape and gives focus back", async () => {
    renderAt("/");
    const { button, dialog } = await openFromSidebar();
    fireEvent.keyDown(dialog, { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(document.activeElement).toBe(button);
  });

  it("closes with the Close button and with a click outside", async () => {
    renderAt("/");
    let { button } = await openFromSidebar();
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(document.activeElement).toBe(button);
    ({ button } = await openFromSidebar());
    fireEvent.mouseDown(document.querySelector(".dialog-backdrop")!);
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(document.activeElement).toBe(button);
  });

  it("keeps focus inside while open", async () => {
    renderAt("/");
    const { dialog } = await openFromSidebar();
    const close = within(dialog).getByRole("button", { name: "Close" });
    const tab = within(dialog).getByRole("tab", { name: "Connections" });
    expect(document.activeElement).toBe(tab);
    // Shift+Tab from the first stop goes to the last; Tab from the last comes back to the first.
    close.focus();
    fireEvent.keyDown(close, { key: "Tab", shiftKey: true });
    // A row under a closed More platforms is hidden, so it is not a stop (DECISIONS 280).
    const stops = Array.from(dialog.querySelectorAll<HTMLElement>("a[href], button:not([disabled]), input")).filter((el) => el.tabIndex >= 0 && el.closest("[hidden]") === null);
    expect(document.activeElement).toBe(stops.at(-1));
    fireEvent.keyDown(document.activeElement!, { key: "Tab" });
    expect(document.activeElement).toBe(close);
  });

  it("opens with Cmd+comma", async () => {
    renderAt("/");
    await screen.findByRole("list", { name: "Agents" });
    fireEvent.keyDown(window, { key: ",", metaKey: true });
    expect(await screen.findByRole("dialog", { name: "Settings" })).toBeTruthy();
  });

  it("opens over the Inbox at /settings, and closing it goes to the Inbox", async () => {
    const { history } = renderAt("/settings");
    expect(await screen.findByRole("dialog", { name: "Settings" })).toBeTruthy();
    expect(await screen.findByRole("list", { name: "Needs you, soonest first" })).toBeTruthy();
    fireEvent.keyDown(screen.getByRole("dialog"), { key: "Escape" });
    await waitFor(() => expect(history.location.pathname).toBe("/"));
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("moves between sections with the arrow keys", async () => {
    renderAt("/");
    const { dialog } = await openFromSidebar();
    expect(within(dialog).getByText(/Semper is showing made-up agents/)).toBeTruthy();
    fireEvent.keyDown(within(dialog).getByRole("tab", { name: "Connections" }), { key: "ArrowDown" });
    expect(within(dialog).getByRole("tab", { name: "Semper bots" }).getAttribute("aria-selected")).toBe("true");
    fireEvent.keyDown(within(dialog).getByRole("tab", { name: "Semper bots" }), { key: "ArrowDown" });
    expect(within(dialog).getByRole("tab", { name: "Usage" }).getAttribute("aria-selected")).toBe("true");
    fireEvent.keyDown(within(dialog).getByRole("tab", { name: "Usage" }), { key: "ArrowDown" });
    expect(within(dialog).getByRole("tab", { name: "Appearance" }).getAttribute("aria-selected")).toBe("true");
    expect(within(dialog).getByRole("radio", { name: "System" })).toBeTruthy();
    fireEvent.keyDown(within(dialog).getByRole("tab", { name: "Appearance" }), { key: "ArrowDown" });
    expect(within(dialog).getByRole("tab", { name: "Sending" }).getAttribute("aria-selected")).toBe("true");
  });

  it("keeps the selected section in view across a layout change", async () => {
    let narrow = false;
    vi.stubGlobal("matchMedia", (query: string) => ({ matches: narrow && query === "(max-width: 760px)" }));
    try {
      renderAt("/settings");
      const nav = await screen.findByRole("tablist", { name: "Sections" });
      expect(nav.getAttribute("aria-orientation")).toBe("vertical");
      const first = within(nav).getByRole("tab", { name: "Connections" });
      const last = within(nav).getByRole("tab", { name: "Version" });
      screen.getByRole("tabpanel").scrollTop = 250;
      fireEvent.keyDown(first, { key: "End" });
      expect(document.activeElement).toBe(last);
      expect(screen.getByRole("tabpanel", { name: "Version" }).scrollTop).toBe(0);

      last.scrollIntoView = vi.fn();
      narrow = true;
      fireEvent(window, new Event("resize"));
      expect(nav.getAttribute("aria-orientation")).toBe("horizontal");
      expect(last.scrollIntoView).toHaveBeenCalledWith({ block: "nearest", inline: "nearest" });
      fireEvent.keyDown(last, { key: "ArrowLeft" });
      const receipts = within(nav).getByRole("tab", { name: "Run receipts" });
      expect(document.activeElement).toBe(receipts);
      fireEvent.keyDown(receipts, { key: "Home" });
      expect(document.activeElement).toBe(first);
      expect(first.getAttribute("aria-selected")).toBe("true");
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("turns pausing and resuming routines on and off in Sending, off by default, kept in this browser", async () => {
    renderAt("/");
    const { dialog } = await openFromSidebar();
    fireEvent.click(within(dialog).getByRole("tab", { name: "Sending" }));
    const group = within(dialog).getByRole("group", { name: "Pause and resume routines from Semper" });
    expect((within(group).getByRole("radio", { name: "Off" }) as HTMLInputElement).checked).toBe(true);
    fireEvent.click(within(group).getByRole("radio", { name: "On" }));
    expect(window.localStorage.getItem("semper.routinePause")).toBe("on");
    expect(within(group).getByText(/Each pause or resume still waits for your click/)).toBeTruthy();
    fireEvent.click(within(group).getByRole("radio", { name: "Off" }));
    expect(window.localStorage.getItem("semper.routinePause")).toBeNull();
  });
});

describe("Connections", () => {
  it("in lab mode, a stand-in's row says it is the lab's, not demo mode", async () => {
    const getServerInfo: SemperData["getServerInfo"] = async () =>
      create(GetServerInfoResponseSchema, { version: "dev", lab: "Lab mode: this is a scratch Semper in /tmp/lab, not your real Semper." });
    const getProviderStatus: SemperData["getProviderStatus"] = async () =>
      create(GetProviderStatusResponseSchema, { providers: [provider(ProviderHealth.OK, now, { credentialSource: "mock" })] });
    renderAt("/settings", { ...demoData(now), getServerInfo, getProviderStatus });
    const hermes = await screen.findByRole("listitem", { name: "Hermes Agent" });
    expect(await within(hermes).findByText(/Lab mode: the lab's stand-in for Hermes/)).toBeTruthy();
    expect(within(hermes).queryByText(/Demo mode/)).toBeNull();
  });

  it("lists every platform with its status, and only what Semper connects to can act", async () => {
    renderAt("/settings");
    const hermes = await screen.findByRole("listitem", { name: "Hermes Agent" });
    expect(await within(hermes).findByText("Connected")).toBeTruthy();
    expect(within(hermes).getByText("Checked 4 s ago.")).toBeTruthy();
    expect((within(hermes).getByRole("button", { name: "Check now" }) as HTMLButtonElement).disabled).toBe(false);
    // Grok Bot has one way in: its Connect opens the guide (DECISIONS 175).
    const grok = screen.getByRole("listitem", { name: "Grok Bot" });
    expect(await within(grok).findByText("Not connected")).toBeTruthy();
    expect((within(grok).getByRole("button", { name: "Connect" }) as HTMLButtonElement).disabled).toBe(false);
    await openMore();
    for (const [name, line] of [["OpenClaw", "Coming later"]] as const) {
      const row = screen.getByRole("listitem", { name });
      expect(within(row).getByText("Not connected")).toBeTruthy();
      expect(within(row).getByText(line)).toBeTruthy();
      expect((within(row).getByRole("button", { name: "Connect" }) as HTMLButtonElement).disabled).toBe(true);
    }
  });

  it("says which of Claude's scheduled work no app can read yet, with a link to it and no Connect", async () => {
    renderAt("/settings");
    await openMore();
    // Claude Duet reports through the Semper connector now (DECISIONS 203, amends 088).
    for (const name of ["Claude Cowork scheduled tasks", "Claude chat scheduled tasks", "Claude in Chrome shortcuts"]) {
      const row = await screen.findByRole("listitem", { name });
      expect(within(row).getByText("Not readable")).toBeTruthy();
      expect(within(row).getByText(/^Claude has no way for other apps to read these yet\./)).toBeTruthy();
      expect(within(row).queryByRole("button")).toBeNull();
      expect(within(row).getByRole("link").getAttribute("href")).toMatch(/^https:\/\//);
    }
  });

  it("turns Claude Desktop's local tasks on without a key", async () => {
    window.localStorage.setItem(EARLY_KEY, "on"); // not offered yet (DECISIONS 405)
    const demo = demoData(now);
    const connectProvider = vi.fn().mockResolvedValue(
      create(ConnectProviderResponseSchema, { status: { ...provider(ProviderHealth.OK, now), provider: "claude-desktop", credentialSource: "local-files" } }),
    );
    renderAt("/settings", { ...demo, connectProvider });
    await openMore();
    const row = await screen.findByRole("listitem", { name: "Claude Desktop local tasks" });
    expect(within(row).getByText("Off")).toBeTruthy();
    fireEvent.click(within(row).getByRole("button", { name: "Turn on" }));
    await waitFor(() => expect(connectProvider).toHaveBeenCalledTimes(1));
    expect(connectProvider.mock.calls[0]![0]).toEqual({ provider: "claude-desktop" });
  });

  it("offers Retry when a provider does not answer, and sends it", async () => {
    const lost = provider(ProviderHealth.DISCONNECTED, now);
    const retryProvider = vi.fn().mockResolvedValue(create(RetryProviderResponseSchema, { status: provider(ProviderHealth.OK, now) }));
    renderAt("/settings", {
      ...demoData(now),
      getProviderStatus: async () => create(GetProviderStatusResponseSchema, { providers: [lost] }),
      retryProvider,
    });
    const row = await screen.findByRole("listitem", { name: "Hermes Agent" });
    expect(await within(row).findByText("Degraded")).toBeTruthy();
    fireEvent.click(within(row).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(retryProvider).toHaveBeenCalledWith({ provider: "hermes" }));
  });
});

describe("Connections: a provider refused Semper (DECISIONS 180)", () => {
  const stop = (o: { cause?: string; scope: string; what?: string; status?: number; message: string; canAllowAgain?: boolean }) =>
    create(ProviderStopSchema, { cause: "refused", canAllowAgain: true, since: timestampFromDate(now), ...o });
  const reads = stop({ scope: "all", what: "reads", status: 403, message: "Forbidden" });
  const sends = stop({ scope: "sends", what: "sends", status: 403, message: "Not permitted on this key" });
  const daemon = (hermes: () => ProviderStatus, over: Partial<SemperData> = {}): SemperData => ({
    ...demoData(now),
    getProviderStatus: async () => create(GetProviderStatusResponseSchema, { providers: [hermes()] }),
    ...over,
  });

  it("says reads are stopped, what the provider said, and turns them back on only after a confirm", async () => {
    const state = { stopped: true };
    const hermes = () => (state.stopped ? provider(ProviderHealth.STOPPED, now, { reason: "refused", stops: [reads] }) : provider(ProviderHealth.OK, now));
    const allowProviderAgain = vi.fn().mockImplementation(async () => {
      state.stopped = false;
      return create(AllowProviderAgainResponseSchema, { status: hermes() });
    });
    renderAt("/settings", daemon(hermes, { allowProviderAgain }));
    const row = await screen.findByRole("listitem", { name: "Hermes Agent" });
    expect(await within(row).findByText("Stopped")).toBeTruthy();
    expect(within(row).getByText("Hermes refused Semper's reads. Semper will not try another way.")).toBeTruthy();
    expect(within(row).getByText("Hermes answered HTTP 403: Forbidden.")).toBeTruthy();

    fireEvent.click(within(row).getByRole("button", { name: "Turn back on" }));
    let confirm = await screen.findByRole("dialog", { name: "Turn Hermes's reads back on?" });
    expect(within(confirm).getByText("Semper will try the same way once more. If Hermes refuses it again, Semper stops again.")).toBeTruthy();
    fireEvent.click(within(confirm).getByRole("button", { name: "Keep it off" }));
    expect(allowProviderAgain).not.toHaveBeenCalled();

    fireEvent.click(within(row).getByRole("button", { name: "Turn back on" }));
    confirm = await screen.findByRole("dialog", { name: "Turn Hermes's reads back on?" });
    fireEvent.click(within(confirm).getByRole("button", { name: "Turn back on" }));
    await waitFor(() => expect(allowProviderAgain).toHaveBeenCalledWith({ provider: "hermes", scope: "all" }));
    expect(await within(row).findByText("Connected")).toBeTruthy();
  });

  it("keeps the row connected when only sends are stopped, with a line and its own button", async () => {
    const allowProviderAgain = vi.fn().mockResolvedValue(create(AllowProviderAgainResponseSchema, {}));
    renderAt("/settings", daemon(() => provider(ProviderHealth.OK, now, { stops: [sends] }), { allowProviderAgain }));
    const row = await screen.findByRole("listitem", { name: "Hermes Agent" });
    expect(await within(row).findByText("Connected")).toBeTruthy();
    expect(within(row).getByText("Hermes refused Semper's sends. Semper will not try another way.")).toBeTruthy();
    fireEvent.click(within(row).getByRole("button", { name: "Turn back on" }));
    const confirm = await screen.findByRole("dialog", { name: "Turn Hermes's sends back on?" });
    fireEvent.click(within(confirm).getByRole("button", { name: "Turn back on" }));
    await waitFor(() => expect(allowProviderAgain).toHaveBeenCalledWith({ provider: "hermes", scope: "sends" }));
  });

  it("says the Semper team switched it off, with no button, and the sidebar says it in the failed light", async () => {
    const remote = stop({ cause: "remote", scope: "all", message: "Hermes asked us to pause", canAllowAgain: false });
    renderAt("/settings", daemon(() => provider(ProviderHealth.STOPPED, now, { reason: "remote", stops: [remote] })));
    const row = await screen.findByRole("listitem", { name: "Hermes Agent" });
    expect(await within(row).findByText("Switched off")).toBeTruthy();
    const line = "The Semper team switched Hermes off for every Semper: Hermes asked us to pause. It comes back when a newer release says so.";
    expect(within(row).getByText(line)).toBeTruthy();
    expect(within(row).queryByRole("button", { name: /Turn back on|Retry|Check now/ })).toBeNull();
  });

  it("keeps a message from going while the provider refused sends", async () => {
    const demo = demoData(now);
    renderAt("/agent/claude:demo-blog", {
      ...demo,
      async getSnapshot(req, opts) {
        const snap = await demo.getSnapshot(req, opts);
        snap.providers = snap.providers.map((p) => (p.provider === "claude" ? { ...p, stops: [sends] } : p));
        return snap;
      },
    });
    const box = (await screen.findByRole("textbox", { name: /Message/ })) as HTMLTextAreaElement;
    fireEvent.change(box, { target: { value: "Write it up" } });
    await waitFor(() => expect((screen.getByRole("button", { name: "Send" }) as HTMLButtonElement).disabled).toBe(true));
  });
});

describe("Connections: Hermes Agent", () => {
  const hermes = (health: ProviderHealth) =>
    provider(health, now, { provider: "hermes", credentialSource: "keychain", address: "http://127.0.0.1:8642" });

  it("offers Connect while Hermes is not connected, and connects with the address and key", async () => {
    const demo = unset();
    let connected = false;
    const connectProvider = vi.fn().mockImplementation(async () => {
      connected = true;
      return create(ConnectProviderResponseSchema, { status: hermes(ProviderHealth.UNSPECIFIED) });
    });
    const data: SemperData = {
      ...demo,
      getProviderStatus: async () =>
        create(GetProviderStatusResponseSchema, { providers: [...(connected ? [hermes(ProviderHealth.OK)] : [])] }),
      connectProvider,
    };
    renderAt("/settings", data);
    const row = await screen.findByRole("listitem", { name: "Hermes Agent" });
    expect(within(row).getByText("Not connected")).toBeTruthy();
    expect(within(row).getByText("Connect a Hermes Agent on this computer, or on another machine over https.")).toBeTruthy();
    fireEvent.click(within(row).getByRole("button", { name: "Connect" }));

    const form = await within(row).findByRole("form", { name: "Connect Hermes Agent" });
    const address = within(form).getByLabelText("Address") as HTMLInputElement;
    const key = within(form).getByLabelText("API key") as HTMLInputElement;
    expect(address.value).toBe("http://127.0.0.1:8642");
    expect(key.type).toBe("password");
    expect(key.autocomplete).toBe("off");
    fireEvent.change(key, { target: { value: "hk-local-key-1" } });
    fireEvent.click(within(form).getByRole("button", { name: "Connect" }));

    await waitFor(() =>
      expect(connectProvider).toHaveBeenCalledWith({ provider: "hermes", baseUrl: "http://127.0.0.1:8642", apiKey: "hk-local-key-1" }),
    );
    expect(await within(row).findByText("Connected")).toBeTruthy();
    expect(within(row).queryByRole("form")).toBeNull();
    expect(within(row).getByText("Reads Hermes at http://127.0.0.1:8642. The key is in your keychain.")).toBeTruthy();
  });

  it("connects a Hermes on another machine by its https address, and says where it reads it (DECISIONS 109)", async () => {
    const demo = unset();
    const far = (health: ProviderHealth) =>
      provider(health, now, { provider: "hermes", credentialSource: "keychain", address: "https://vps.tail1234.ts.net" });
    let connected = false;
    const connectProvider = vi.fn().mockImplementation(async () => {
      connected = true;
      return create(ConnectProviderResponseSchema, { status: far(ProviderHealth.UNSPECIFIED) });
    });
    const data: SemperData = {
      ...demo,
      getProviderStatus: async () =>
        create(GetProviderStatusResponseSchema, { providers: [...(connected ? [far(ProviderHealth.OK)] : [])] }),
      connectProvider,
    };
    renderAt("/settings", data);
    const row = await screen.findByRole("listitem", { name: "Hermes Agent" });
    fireEvent.click(within(row).getByRole("button", { name: "Connect" }));
    const form = await within(row).findByRole("form", { name: "Connect Hermes Agent" });
    expect(
      within(form).getByText("On this computer, or an https address for a Hermes on another machine, such as the one tailscale serve gives you."),
    ).toBeTruthy();
    fireEvent.change(within(form).getByLabelText("Address"), { target: { value: " https://vps.tail1234.ts.net " } });
    fireEvent.change(within(form).getByLabelText("API key"), { target: { value: "hk-remote-key-1" } });
    fireEvent.click(within(form).getByRole("button", { name: "Connect" }));
    await waitFor(() =>
      expect(connectProvider).toHaveBeenCalledWith({ provider: "hermes", baseUrl: "https://vps.tail1234.ts.net", apiKey: "hk-remote-key-1" }),
    );
    expect(await within(row).findByText("Connected")).toBeTruthy();
    expect(within(row).getByText("Reads Hermes at https://vps.tail1234.ts.net. The key is in your keychain.")).toBeTruthy();
    expect(row.textContent).not.toContain("hk-remote-key-1");
  });

  it("says what to do when the address is plain http to another machine", async () => {
    const demo = unset();
    const line = "Use an https address for a Hermes on another machine. Tailscale Serve or a reverse proxy gives you one.";
    const data: SemperData = {
      ...demo,
      connectProvider: async () => {
        throw new ConnectError(line, Code.InvalidArgument);
      },
    };
    renderAt("/settings", data);
    const row = await screen.findByRole("listitem", { name: "Hermes Agent" });
    fireEvent.click(within(row).getByRole("button", { name: "Connect" }));
    const form = await within(row).findByRole("form", { name: "Connect Hermes Agent" });
    fireEvent.change(within(form).getByLabelText("Address"), { target: { value: "http://vps.example.com:8642" } });
    fireEvent.change(within(form).getByLabelText("API key"), { target: { value: "hk-remote-key-1" } });
    fireEvent.click(within(form).getByRole("button", { name: "Connect" }));
    expect((await within(form).findByRole("alert")).textContent).toBe(line);
  });

  it("names a certificate problem in the row, with Retry", async () => {
    const demo = unset();
    const data: SemperData = {
      ...demo,
      getProviderStatus: async () =>
        create(GetProviderStatusResponseSchema, {
          providers: [
            provider(ProviderHealth.DEGRADED, now, {
              provider: "hermes",
              credentialSource: "keychain",
              address: "https://vps.tail1234.ts.net",
              reason: "certificate: its certificate is not signed by an authority this computer trusts",
            }),
          ],
        }),
    };
    renderAt("/settings", data);
    const row = await screen.findByRole("listitem", { name: "Hermes Agent" });
    expect(await within(row).findByText("Degraded")).toBeTruthy();
    expect(
      within(row).getByText(
        "Semper stopped reading Hermes: its certificate is not signed by an authority this computer trusts. The key was not sent. Fix the certificate on the server, then click Retry.",
      ),
    ).toBeTruthy();
    expect(within(row).getByRole("button", { name: "Retry" })).toBeTruthy();
    expect(within(row).getByText("Reads Hermes at https://vps.tail1234.ts.net. The key is in your keychain.")).toBeTruthy();
  });

  it("shows why a connect was refused and keeps the form open", async () => {
    const demo = unset();
    const data: SemperData = {
      ...demo,
      connectProvider: async () => {
        throw new ConnectError("Hermes refused the key. Check API_SERVER_KEY in ~/.hermes/.env.", Code.FailedPrecondition);
      },
    };
    renderAt("/settings", data);
    const row = await screen.findByRole("listitem", { name: "Hermes Agent" });
    fireEvent.click(within(row).getByRole("button", { name: "Connect" }));
    const form = await within(row).findByRole("form", { name: "Connect Hermes Agent" });
    fireEvent.change(within(form).getByLabelText("API key"), { target: { value: "wrong" } });
    fireEvent.click(within(form).getByRole("button", { name: "Connect" }));
    expect((await within(form).findByRole("alert")).textContent).toBe("Hermes refused the key. Check API_SERVER_KEY in ~/.hermes/.env.");
    expect(within(row).getByRole("form")).toBeTruthy();
  });

  it("does not send an empty key", async () => {
    const demo = unset();
    const connectProvider = vi.fn();
    renderAt("/settings", { ...demo, connectProvider });
    const row = await screen.findByRole("listitem", { name: "Hermes Agent" });
    fireEvent.click(within(row).getByRole("button", { name: "Connect" }));
    const form = await within(row).findByRole("form", { name: "Connect Hermes Agent" });
    expect((within(form).getByRole("button", { name: "Connect" }) as HTMLButtonElement).disabled).toBe(true);
    expect(connectProvider).not.toHaveBeenCalled();
  });

  it("disconnects a connected Hermes", async () => {
    const demo = unset();
    const disconnectProvider = vi.fn().mockResolvedValue(create(DisconnectProviderResponseSchema, {}));
    const data: SemperData = {
      ...demo,
      getProviderStatus: async () => create(GetProviderStatusResponseSchema, { providers: [hermes(ProviderHealth.OK)] }),
      disconnectProvider,
    };
    renderAt("/settings", data);
    const row = await screen.findByRole("listitem", { name: "Hermes Agent" });
    expect(await within(row).findByText("Connected")).toBeTruthy();
    fireEvent.click(within(row).getByRole("button", { name: "Disconnect" }));
    await waitFor(() => expect(disconnectProvider).toHaveBeenCalledWith({ provider: "hermes" }));
  });
});

describe("Connections: Claude", () => {
  // Built and tested, and not offered yet (DECISIONS 405).
  beforeEach(() => window.localStorage.setItem(EARLY_KEY, "on"));
  afterEach(() => window.localStorage.clear());

  it("connects Claude in a workspace, and says where Console links open (DECISIONS 103)", async () => {
    const demo = unset();
    const claude = provider(ProviderHealth.OK, now, { provider: "claude", credentialSource: "keychain", workspaceId: "wrkspc_01team" });
    const connectProvider = vi.fn().mockResolvedValue(create(ConnectProviderResponseSchema, { status: claude }));
    renderAt("/settings", { ...demo, connectProvider });
    await openMore();
    const row = await screen.findByRole("listitem", { name: "Claude Managed Agents" });
    fireEvent.click(within(row).getByRole("button", { name: "Connect" }));
    const form = await within(row).findByRole("form", { name: "Connect Claude Managed Agents" });
    fireEvent.change(within(form).getByLabelText("API key"), { target: { value: "sk-ant-api03-test" } });
    fireEvent.change(within(form).getByLabelText("Workspace (optional)"), {
      target: { value: " https://platform.claude.com/workspaces/wrkspc_01team/sessions " },
    });
    fireEvent.click(within(form).getByRole("button", { name: "Connect" }));
    await waitFor(() =>
      expect(connectProvider).toHaveBeenCalledWith({
        provider: "claude",
        baseUrl: "",
        apiKey: "sk-ant-api03-test",
        environmentId: "",
        workspaceId: "https://platform.claude.com/workspaces/wrkspc_01team/sessions",
      }),
    );
  });

  it("connects Claude Managed Agents with an API key, and an environment when given", async () => {
    const demo = unset();
    const connectProvider = vi.fn().mockResolvedValue(
      create(ConnectProviderResponseSchema, { status: provider(ProviderHealth.UNSPECIFIED, now, { provider: "claude", credentialSource: "keychain" }) }),
    );
    renderAt("/settings", { ...demo, connectProvider });
    await openMore();
    const row = await screen.findByRole("listitem", { name: "Claude Managed Agents" });
    expect(within(row).getByText("Connect with a Claude API key. Semper reads every agent in its workspace.")).toBeTruthy();
    fireEvent.click(within(row).getByRole("button", { name: "Connect" }));
    const form = await within(row).findByRole("form", { name: "Connect Claude Managed Agents" });
    const key = within(form).getByLabelText("API key") as HTMLInputElement;
    expect(key.type).toBe("password");
    fireEvent.change(key, { target: { value: "sk-ant-api03-test" } });
    fireEvent.change(within(form).getByLabelText("Environment (optional)"), { target: { value: " env_01cloud " } });
    fireEvent.click(within(form).getByRole("button", { name: "Connect" }));
    await waitFor(() =>
      expect(connectProvider).toHaveBeenCalledWith({ provider: "claude", baseUrl: "", apiKey: "sk-ant-api03-test", environmentId: "env_01cloud", workspaceId: "" }),
    );
    await waitFor(() => expect(within(row).queryByRole("form")).toBeNull());
  });

  it("adds a routine with its name, fire URL and token, lists it, and removes it", async () => {
    const demo = unset();
    const routines = provider(ProviderHealth.OK, now, { provider: "claude-routines", credentialSource: "keychain", address: "https://api.anthropic.com" });
    const nightly = bot("Nightly review", undefined, {
      botKey: "claude-routines:trig_01nightly",
      provider: "claude-routines",
      providerBotId: "trig_01nightly",
    });
    const connectProvider = vi.fn().mockResolvedValue(create(ConnectProviderResponseSchema, { status: routines }));
    const disconnectProvider = vi.fn().mockResolvedValue(create(DisconnectProviderResponseSchema, {}));
    renderAt("/settings", {
      ...demo,
      getSnapshot: async () => snapshot({ bots: [nightly], providers: [routines], now }),
      getProviderStatus: async () => create(GetProviderStatusResponseSchema, { providers: [routines] }),
      connectProvider,
      disconnectProvider,
    });
    const row = await screen.findByRole("listitem", { name: "Claude Code routines" });
    expect(await within(row).findByText("1 routine")).toBeTruthy();
    expect(within(row).getByText("Semper starts them with what you type. Claude Code has no API to read what they did.")).toBeTruthy();
    expect(within(row).getByText("Nightly review")).toBeTruthy();

    fireEvent.click(within(row).getByRole("button", { name: "Add routine" }));
    const form = await within(row).findByRole("form", { name: "Add a Claude Code routine" });
    const token = within(form).getByLabelText("Token") as HTMLInputElement;
    expect(token.type).toBe("password");
    fireEvent.change(within(form).getByLabelText("Name"), { target: { value: "Alert triage" } });
    fireEvent.change(within(form).getByLabelText("Fire URL"), {
      target: { value: "https://api.anthropic.com/v1/claude_code/routines/trig_01triage/fire" },
    });
    fireEvent.change(token, { target: { value: "sk-ant-oat01-test" } });
    fireEvent.click(within(form).getByRole("button", { name: "Add" }));
    await waitFor(() =>
      expect(connectProvider).toHaveBeenCalledWith({
        provider: "claude-routines",
        baseUrl: "https://api.anthropic.com/v1/claude_code/routines/trig_01triage/fire",
        apiKey: "sk-ant-oat01-test",
        name: "Alert triage",
      }),
    );

    fireEvent.click(within(row).getByRole("button", { name: "Remove Nightly review" }));
    await waitFor(() => expect(disconnectProvider).toHaveBeenCalledWith({ provider: "claude-routines", botId: "trig_01nightly" }));
  });
});

describe("Appearance", () => {
  afterEach(() => {
    window.localStorage.clear();
    delete document.documentElement.dataset.accent;
  });

  it("starts on the Semper accent, and each swatch is named", async () => {
    renderAt("/settings");
    const dialog = await screen.findByRole("dialog", { name: "Settings" });
    fireEvent.click(within(dialog).getByRole("tab", { name: "Appearance" }));
    const group = within(dialog).getByRole("group", { name: "Accent color" });
    const swatches = within(group).getAllByRole("radio");
    expect(swatches.map((r) => r.getAttribute("aria-label"))).toEqual(["Semper", "Teal", "Green", "Amber", "Rose", "Graphite"]);
    expect((within(group).getByRole("radio", { name: "Semper" }) as HTMLInputElement).checked).toBe(true);
    expect(swatches.map((r) => r.closest("label")?.getAttribute("title"))).toEqual(["Semper", "Teal", "Green", "Amber", "Rose", "Graphite"]);
  });

  it("sets data-accent on the page and keeps the choice", async () => {
    const { unmount } = renderAt("/settings");
    const dialog = await screen.findByRole("dialog", { name: "Settings" });
    fireEvent.click(within(dialog).getByRole("tab", { name: "Appearance" }));
    fireEvent.click(within(dialog).getByRole("radio", { name: "Teal" }));
    expect(document.documentElement.dataset.accent).toBe("teal");
    expect(window.localStorage.getItem("semper.accent")).toBe("teal");
    unmount();
    renderAt("/settings");
    const again = await screen.findByRole("dialog", { name: "Settings" });
    fireEvent.click(within(again).getByRole("tab", { name: "Appearance" }));
    expect((within(again).getByRole("radio", { name: "Teal" }) as HTMLInputElement).checked).toBe(true);
  });

  it("has no setting for the logos beside the names: every bot shows its maker's (DECISIONS 404)", async () => {
    // A browser that had turned the shapes off, or never did, sees the same.
    window.localStorage.setItem("semper.agentLooks", "off");
    renderAt("/agent/claude:demo-blog");
    const sidebar = await screen.findByRole("list", { name: "Agents" });
    expect(sidebar.querySelectorAll(".agent-mark .logo[data-platform='claude']").length).toBeGreaterThan(0);
    const { dialog } = await openFromSidebar();
    fireEvent.click(within(dialog).getByRole("tab", { name: "Appearance" }));
    expect(within(dialog).queryByRole("group", { name: "Agent marks" })).toBeNull();
    window.localStorage.removeItem("semper.agentLooks");
  });
});

describe("Show site icons on links (DECISIONS 195)", () => {
  it("is on by default, says what the site learns, and turns off through the daemon", async () => {
    const sets: boolean[] = [];
    let enabled = true;
    const data: SemperData = {
      ...demoData(now),
      getSiteIcons: async () => create(GetSiteIconsResponseSchema, { siteIcons: { enabled, whyNot: "" } }),
      setSiteIcons: async (req) => {
        sets.push(req.enabled ?? false);
        enabled = req.enabled ?? false;
        return create(SetSiteIconsResponseSchema, { siteIcons: { enabled, whyNot: "" } });
      },
    };
    renderAt("/settings", data);
    const dialog = await screen.findByRole("dialog", { name: "Settings" });
    fireEvent.click(within(dialog).getByRole("tab", { name: "Appearance" }));
    const group = await within(dialog).findByRole("group", { name: "Show site icons on links" });
    await waitFor(() => expect((within(group).getByRole("radio", { name: "On" }) as HTMLInputElement).checked).toBe(true));
    // The trade-off, in plain words: the site learns its link was shown.
    expect(within(group).getByText(/learns/)).toBeTruthy();
    fireEvent.click(within(group).getByRole("radio", { name: "Off" }));
    await waitFor(() => expect(sets).toEqual([false]));
    await waitFor(() => expect((within(group).getByRole("radio", { name: "Off" }) as HTMLInputElement).checked).toBe(true));
    expect(within(group).getByText(/asks no site/)).toBeTruthy();
  });

  it("says the demo asks no site", async () => {
    renderAt("/settings");
    const dialog = await screen.findByRole("dialog", { name: "Settings" });
    fireEvent.click(within(dialog).getByRole("tab", { name: "Appearance" }));
    const group = await within(dialog).findByRole("group", { name: "Show site icons on links" });
    expect(await within(group).findByText(/The demo shows no site icons/)).toBeTruthy();
  });
});

describe("Notifications", () => {
  afterEach(() => {
    window.localStorage.clear();
    delete window.semperDesktop;
    vi.unstubAllGlobals();
  });

  async function openNotifications() {
    renderAt("/settings");
    const dialog = await screen.findByRole("dialog", { name: "Settings" });
    fireEvent.click(within(dialog).getByRole("tab", { name: "Notifications" }));
    return within(dialog).getByRole("group", { name: "Show a notification when something needs you" });
  }

  it("says so when the browser cannot show any", async () => {
    const group = await openNotifications();
    expect(within(group).getByText("This browser cannot show notifications.")).toBeTruthy();
    expect((within(group).getByRole("radio", { name: "On" }) as HTMLInputElement).disabled).toBe(true);
  });

  it("is off in a browser, and On asks the browser first", async () => {
    const requestPermission = vi.fn().mockResolvedValue("granted");
    const fake = { permission: "default", requestPermission };
    requestPermission.mockImplementation(async () => {
      fake.permission = "granted";
      return "granted";
    });
    vi.stubGlobal("Notification", fake);
    const group = await openNotifications();
    expect((within(group).getByRole("radio", { name: "Off" }) as HTMLInputElement).checked).toBe(true);
    fireEvent.click(within(group).getByRole("radio", { name: "On" }));
    await waitFor(() => expect((within(group).getByRole("radio", { name: "On" }) as HTMLInputElement).checked).toBe(true));
    expect(requestPermission).toHaveBeenCalledTimes(1);
    expect(window.localStorage.getItem("semper.notify")).toBe("on");
    expect(within(group).getByText(/while this tab is open/)).toBeTruthy();
  });

  it("stays off when the browser says no, and says how to allow it", async () => {
    const fake = { permission: "default", requestPermission: vi.fn() };
    fake.requestPermission.mockImplementation(async () => {
      fake.permission = "denied";
      return "denied";
    });
    vi.stubGlobal("Notification", fake);
    const group = await openNotifications();
    fireEvent.click(within(group).getByRole("radio", { name: "On" }));
    expect(await within(group).findByText(/blocks notifications from Semper/)).toBeTruthy();
    expect((within(group).getByRole("radio", { name: "Off" }) as HTMLInputElement).checked).toBe(true);
  });

  it("is on in the desktop app, and Off keeps it off", async () => {
    window.semperDesktop = { notify: vi.fn(), onOpen: vi.fn(() => () => {}) };
    const group = await openNotifications();
    expect((within(group).getByRole("radio", { name: "On" }) as HTMLInputElement).checked).toBe(true);
    fireEvent.click(within(group).getByRole("radio", { name: "Off" }));
    expect(window.localStorage.getItem("semper.notify")).toBe("off");
    expect(within(group).getByText(/No notifications/)).toBeTruthy();
  });

  it("sends a test notification through the desktop app, the same way as a real one", async () => {
    const notify = vi.fn();
    window.semperDesktop = { notify, onOpen: vi.fn(() => () => {}) };
    const group = await openNotifications();
    fireEvent.click(within(group).getByRole("button", { name: "Send a test notification" }));
    expect(notify).toHaveBeenCalledTimes(1);
    expect(notify).toHaveBeenCalledWith({
      group: "semper-test",
      title: "Semper",
      body: "A test notification. A click opens the Inbox.",
      path: "/",
    });
    expect(within(group).getByRole("status").textContent).toBe(
      "Sent. If nothing showed, allow Semper in System Settings, Notifications.",
    );
  });

  it("says what macOS did with the test: shown, or refused with its reason", async () => {
    let report: ((r: { group: string; shown: boolean; error?: string }) => void) | undefined;
    window.semperDesktop = {
      notify: vi.fn(),
      onOpen: vi.fn(() => () => {}),
      onNotifyResult: vi.fn((l) => {
        report = l;
        return () => {};
      }),
    };
    const group = await openNotifications();
    fireEvent.click(within(group).getByRole("button", { name: "Send a test notification" }));
    expect(within(group).getByRole("status").textContent).toBe("Sending it to macOS.");
    act(() => report?.({ group: "semper-test", shown: false, error: "Notifications are not allowed for this application" }));
    expect(within(group).getByRole("status").textContent).toBe(
      "macOS did not show it: Notifications are not allowed for this application. Check System Settings, Notifications, Semper.",
    );
    fireEvent.click(within(group).getByRole("button", { name: "Send a test notification" }));
    act(() => report?.({ group: "semper-test", shown: true }));
    expect(within(group).getByRole("status").textContent).toBe("macOS took it. The first time, macOS asks if Semper may notify you: choose Allow. Still nothing? Check Focus.");
  });

  it("says so when macOS does not answer about the test", async () => {
    window.semperDesktop = { notify: vi.fn(), onOpen: vi.fn(() => () => {}), onNotifyResult: vi.fn(() => () => {}) };
    const group = await openNotifications();
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      fireEvent.click(within(group).getByRole("button", { name: "Send a test notification" }));
      act(() => vi.advanceTimersByTime(5_000));
      expect(within(group).getByRole("status").textContent).toBe("macOS did not answer. Check System Settings, Notifications, Semper.");
    } finally {
      vi.useRealTimers();
    }
  });

  it("sends a test notification in a browser once it is allowed", async () => {
    const shown: { title: string; body?: string }[] = [];
    class FakeNotification {
      static permission = "granted";
      static requestPermission = vi.fn();
      onclick: (() => void) | null = null;
      constructor(title: string, opts?: { body?: string }) {
        shown.push({ title, body: opts?.body });
      }
      close() {}
    }
    vi.stubGlobal("Notification", FakeNotification);
    window.localStorage.setItem("semper.notify", "on");
    const group = await openNotifications();
    fireEvent.click(within(group).getByRole("button", { name: "Send a test notification" }));
    expect(shown).toEqual([{ title: "Semper", body: "A test notification. A click opens the Inbox." }]);
    expect(within(group).getByRole("status").textContent).toBe("Sent. If nothing showed, allow notifications for this site in your browser.");
  });

  it("offers no test while notifications are off", async () => {
    window.semperDesktop = { notify: vi.fn(), onOpen: vi.fn(() => () => {}) };
    window.localStorage.setItem("semper.notify", "off");
    const group = await openNotifications();
    expect(within(group).queryByRole("button", { name: "Send a test notification" })).toBeNull();
  });
});
