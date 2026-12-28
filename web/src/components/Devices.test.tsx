import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { App } from "../App";
import { demoData, DEMO_NO_DEVICES } from "../demo/snapshot";
import {
  ConfirmPairingResponseSchema,
  DeviceSchema,
  ListDevicesResponseSchema,
  PairingState,
  RevokeDeviceResponseSchema,
  StartPairingResponseSchema,
  WatchPairingResponseSchema,
  type WatchPairingResponse,
} from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { qrDark, qrPath } from "../lib/devices";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

async function openDevices(data: SemperData) {
  const history = createMemoryHistory({ initialEntries: ["/settings"] });
  render(<App data={data} since={since} now={now} history={history} />);
  const dialog = await screen.findByRole("dialog", { name: "Settings" });
  fireEvent.click(within(dialog).getByRole("tab", { name: "Devices" }));
  await within(dialog).findByRole("heading", { name: "Devices" });
  return dialog;
}

/** A pairing stream the test drives: push a state, or end it. */
function stream() {
  const queue: WatchPairingResponse[] = [];
  let wake: (() => void) | undefined;
  let done = false;
  return {
    push(m: MessageInitShape<typeof WatchPairingResponseSchema>) {
      queue.push(create(WatchPairingResponseSchema, m));
      wake?.();
    },
    end() {
      done = true;
      wake?.();
    },
    async *iterate(): AsyncGenerator<WatchPairingResponse> {
      for (;;) {
        while (queue.length > 0) yield queue.shift()!;
        if (done) return;
        await new Promise<void>((r) => (wake = r));
      }
    },
  };
}

// A 21-module code with only its corners dark, packed as the daemon packs it.
const modules = new Uint8Array(Math.ceil((21 * 21) / 8));
for (const i of [0, 20, 21 * 20, 21 * 21 - 1]) modules[i >> 3]! |= 1 << (7 - (i & 7));
const offer = create(StartPairingResponseSchema, {
  offerId: "off_1",
  link: "semper://pair?v=1&d=x",
  expiresAt: timestampFromDate(new Date(now.getTime() + 5 * 60_000)),
  qrSize: 21,
  qrModules: modules,
  addresses: ["192.168.1.20:7726"],
});

const iphone = create(DeviceSchema, {
  id: "dev_1",
  name: "Ana's iPhone",
  platform: "ios",
  canApprove: true,
  keyStore: "secure_enclave",
  pairedAt: timestampFromDate(today(8)),
  connected: true,
  lastRoute: "tailnet",
});

describe("Settings, Devices (DECISIONS 222)", () => {
  afterEach(() => window.localStorage.clear());

  it("pairs a phone: a code to scan, the same check code on both screens, then a click on Pair", async () => {
    const watch = stream();
    const confirmPairing = vi.fn(async () => {
      watch.push({ state: PairingState.PAIRED, device: iphone });
      watch.end();
      return create(ConfirmPairingResponseSchema, { device: iphone });
    });
    const cancelPairing = vi.fn();
    const data: SemperData = {
      ...demoData(now),
      startPairing: vi.fn(async () => offer),
      watchPairing: vi.fn(() => watch.iterate()),
      confirmPairing,
      cancelPairing,
    };
    const dialog = await openDevices(data);
    expect(await within(dialog).findByText("No phone is paired yet.")).toBeTruthy();
    // No phone app is in a store yet: the line says where it stands, never "Install Semper on your phone" (DECISIONS 274).
    expect(
      within(dialog).getByText(
        "Semper for phones is not in the App Store or Google Play yet. For now it is Android only, built from Semper's source. Once it is on your phone, show it a code from here.",
      ),
    ).toBeTruthy();
    expect(within(dialog).queryByText(/Install Semper on your phone/)).toBeNull();

    fireEvent.click(within(dialog).getByRole("button", { name: "Pair a phone" }));
    const qr = await within(dialog).findByRole("img", { name: "Pairing code: scan it with the Semper app on your phone" });
    expect(qr.querySelector("path")?.getAttribute("d")).toBe(qrPath(21, modules));
    expect(within(dialog).getByText(/It works once, until/)).toBeTruthy();
    // The phone app cannot scan yet: the offer says so, and where to go instead (DECISIONS 247).
    expect(within(dialog).getByText("Semper for Android cannot scan yet: click Show the link instead and paste it there.")).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Show the link instead" }));
    expect(within(dialog).getByText("semper://pair?v=1&d=x")).toBeTruthy();

    watch.push({ state: PairingState.WAITING });
    watch.push({ heartbeat: true });
    watch.push({ state: PairingState.CLAIMED, deviceName: "Ana's iPhone", platform: "ios", checkCode: "123456", canApprove: true });
    const check = await within(dialog).findByRole("group", { name: "Check code" });
    expect(within(check).getByText("Ana's iPhone (iPhone) asks to pair.")).toBeTruthy();
    expect(within(check).getByText("123 456")).toBeTruthy();

    fireEvent.click(within(check).getByRole("button", { name: "Pair" }));
    expect(confirmPairing).toHaveBeenCalledWith({ offerId: "off_1", checkCode: "123456" });
    expect(await within(dialog).findByText(/Paired Ana's iPhone\. It can answer asks, each one signed on the phone\./)).toBeTruthy();
    expect(cancelPairing).not.toHaveBeenCalled();
  });

  it("says before the click when the phone's approval key is outside a separate chip (DECISIONS 271)", async () => {
    const watch = stream();
    const data: SemperData = { ...demoData(now), startPairing: vi.fn(async () => offer), watchPairing: vi.fn(() => watch.iterate()) };
    const dialog = await openDevices(data);
    fireEvent.click(await within(dialog).findByRole("button", { name: "Pair a phone" }));
    await within(dialog).findByRole("img", { name: /Pairing code/ });
    watch.push({ state: PairingState.CLAIMED, deviceName: "Pixel", platform: "android", checkCode: "123456", canApprove: true, keyStore: "tee" });
    const check = await within(dialog).findByRole("group", { name: "Check code" });
    const key = within(check).getByRole("status", { name: "Pixel's approval key" });
    expect(within(key).getByText("Degraded")).toBeTruthy();
    expect(within(key).getByText("This phone has no StrongBox chip, so its approval key is kept in the processor's secure area instead.")).toBeTruthy();
  });

  it("says where each phone keeps its approval key, with the degraded light where it is weaker, and never guesses (DECISIONS 271)", async () => {
    const phone = (id: string, name: string, platform: string, keyStore: string, canApprove = true) =>
      create(DeviceSchema, { id, name, platform, canApprove, keyStore, pairedAt: timestampFromDate(today(8)) });
    const data: SemperData = {
      ...demoData(now),
      listDevices: vi.fn(async () =>
        create(ListDevicesResponseSchema, {
          devices: [
            iphone,
            phone("dev_s", "Pixel 9", "android", "strongbox"),
            phone("dev_t", "Galaxy", "android", "tee"),
            phone("dev_e", "Emulator", "android", "software"),
            phone("dev_o", "Old phone", "android", ""),
            phone("dev_n", "No lock", "android", "", false),
          ],
        }),
      ),
    };
    const dialog = await openDevices(data);
    const row = async (name: string) => within(dialog).findByRole("listitem", { name });
    const said = async (name: string) => (await row(name)).querySelector(".conn-meta")?.textContent ?? "";
    expect(await said("Ana's iPhone")).toContain("iPhone. Answers asks with a key in its Secure Enclave.");
    expect(await said("Pixel 9")).toContain("Android. Answers asks with a key in its StrongBox chip.");
    expect(await said("Galaxy")).toContain("Android. Answers asks.");
    expect(await said("Old phone")).toContain("Android. Answers asks. Where it keeps its approval key is unknown.");
    expect(await said("No lock")).toContain("Android. Cannot answer asks.");
    for (const [name, why] of [
      ["Galaxy", "It has no StrongBox chip, so its approval key is kept in the processor's secure area instead."],
      ["Emulator", "It has no secure hardware for keys, so its approval key is kept in software."],
    ] as const) {
      const key = within(await row(name)).getByRole("status", { name: `${name}'s approval key` });
      expect(within(key).getByText("Degraded")).toBeTruthy();
      expect(within(key).getByText(why)).toBeTruthy();
    }
    for (const name of ["Ana's iPhone", "Pixel 9", "Old phone", "No lock"]) {
      expect(within(await row(name)).queryByText("Degraded")).toBeNull();
    }
    // Nothing claims Face ID for a phone.
    expect(within(dialog).queryByText(/Face ID/)).toBeNull();
  });

  it("cancels the offer on Cancel, and says why a pairing ended", async () => {
    const watch = stream();
    const cancelPairing = vi.fn(async () => create(ConfirmPairingResponseSchema));
    const data: SemperData = {
      ...demoData(now),
      startPairing: vi.fn(async () => offer),
      watchPairing: vi.fn(() => watch.iterate()),
      cancelPairing: cancelPairing as unknown as SemperData["cancelPairing"],
    };
    const dialog = await openDevices(data);
    fireEvent.click(await within(dialog).findByRole("button", { name: "Pair a phone" }));
    await within(dialog).findByRole("img", { name: /Pairing code/ });
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(cancelPairing).toHaveBeenCalledWith({ offerId: "off_1" }));
    expect(within(dialog).getByRole("button", { name: "Pair a phone" })).toBeTruthy();

    const late = stream();
    data.watchPairing = vi.fn(() => late.iterate());
    fireEvent.click(within(dialog).getByRole("button", { name: "Pair a phone" }));
    await within(dialog).findByRole("img", { name: /Pairing code/ });
    late.push({ state: PairingState.EXPIRED });
    late.end();
    expect(await within(dialog).findByText("The code expired before a phone paired. Start again to get a new one.")).toBeTruthy();
  });

  it("says what to do when this computer is on no home network or tailnet", async () => {
    const data: SemperData = {
      ...demoData(now),
      startPairing: vi.fn(async () => create(StartPairingResponseSchema, { problem: "This computer is not on a home network or a tailnet. Join one, then pair again." })),
    };
    const dialog = await openDevices(data);
    fireEvent.click(await within(dialog).findByRole("button", { name: "Pair a phone" }));
    expect(await within(dialog).findByText("This computer is not on a home network or a tailnet. Join one, then pair again.")).toBeTruthy();
  });

  it("says the demo pairs no phone", async () => {
    const demo = await openDevices(demoData(now));
    fireEvent.click(await within(demo).findByRole("button", { name: "Pair a phone" }));
    expect(await within(demo).findByText(DEMO_NO_DEVICES)).toBeTruthy();
  });

  it("lists paired phones with a light and their route, and unpairs one after asking", async () => {
    const revokeDevice = vi.fn(async () => create(RevokeDeviceResponseSchema));
    const data: SemperData = {
      ...demoData(now),
      listDevices: vi.fn(async () => create(ListDevicesResponseSchema, { devices: [iphone] })),
      revokeDevice,
    };
    const dialog = await openDevices(data);
    const row = await within(dialog).findByRole("listitem", { name: "Ana's iPhone" });
    expect(within(row).getByText("Connected")).toBeTruthy();
    expect(within(row).getByText("Over your tailnet.")).toBeTruthy();
    expect(within(row).getByText(/Answers asks with a key in its Secure Enclave\./)).toBeTruthy();
    expect(within(row).queryByText("Degraded")).toBeNull();
    expect(row.querySelector(".light-shape")?.getAttribute("data-state")).toBe("ran");

    fireEvent.click(within(row).getByRole("button", { name: "Unpair" }));
    expect(revokeDevice).not.toHaveBeenCalled();
    expect(within(row).getByText(/It loses its connection at once/)).toBeTruthy();
    fireEvent.click(within(row).getByRole("button", { name: "Unpair" }));
    await waitFor(() => expect(revokeDevice).toHaveBeenCalledWith({ deviceId: "dev_1" }));
  });

  it("on a phone, pairs nothing and unpairs only itself", async () => {
    const pixel = create(DeviceSchema, { id: "dev_2", name: "Pixel", platform: "android", pairedAt: timestampFromDate(today(7)) });
    const data: SemperData = {
      ...demoData(now),
      listDevices: vi.fn(async () => create(ListDevicesResponseSchema, { devices: [iphone, pixel], thisDeviceId: "dev_1" })),
    };
    const dialog = await openDevices(data);
    const mine = await within(dialog).findByRole("listitem", { name: "Ana's iPhone" });
    expect(within(dialog).queryByRole("button", { name: "Pair a phone" })).toBeNull();
    expect(within(dialog).getByText("Pair another phone in Settings, Devices on your computer.")).toBeTruthy();
    expect(within(mine).getByText("(this phone)")).toBeTruthy();
    expect(within(mine).getByRole("button", { name: "Unpair" })).toBeTruthy();
    const other = within(dialog).getByRole("listitem", { name: "Pixel" });
    expect(within(other).queryByRole("button", { name: "Unpair" })).toBeNull();
    expect(within(other).getByText("Not seen since Semper started.")).toBeTruthy();
    expect(within(other).getByText(/Cannot answer asks\./)).toBeTruthy();
  });
});

describe("Settings, Devices on a phone whose key is outside StrongBox", () => {
  afterEach(() => {
    delete window.semperPhone;
  });

  it("shows the degraded light and why", async () => {
    window.semperPhone = {
      platform: "android",
      canApprove: true,
      canScan: false,
      keyStore: "software",
      link: vi.fn(),
      scan: vi.fn(),
      pair: vi.fn(),
      signApproval: vi.fn(),
      forget: vi.fn(),
    };
    const data: SemperData = {
      ...demoData(now),
      listDevices: vi.fn(async () => create(ListDevicesResponseSchema, { devices: [iphone], thisDeviceId: "dev_1" })),
    };
    const dialog = await openDevices(data);
    const key = await within(dialog).findByRole("status", { name: "This phone's approval key" });
    expect(within(key).getByText("Degraded")).toBeTruthy();
    expect(within(key).getByText("This phone has no secure hardware for keys, so its approval key is kept in software.")).toBeTruthy();
  });
});

describe("qrPath", () => {
  it("draws one square per dark module, read as the daemon packs them", () => {
    expect(qrDark(21, modules, 0, 0)).toBe(true);
    expect(qrDark(21, modules, 1, 0)).toBe(false);
    expect(qrDark(21, modules, 20, 20)).toBe(true);
    expect(qrPath(21, modules)).toBe("M0 0h1v1h-1zM20 0h1v1h-1zM0 20h1v1h-1zM20 20h1v1h-1z");
  });
});
