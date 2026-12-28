import { describe, expect, it, vi } from "vitest";
import { installCapacitorBridge, type SemperKeysPlugin, type SemperLinkPlugin } from "./capacitorBridge";
import { signCancelled } from "./deviceAnswer";

function fakeWindow(link: Partial<SemperLinkPlugin>, keys: Partial<SemperKeysPlugin>, native = true, platform = "ios"): Window {
  return { Capacitor: { isNativePlatform: () => native, getPlatform: () => platform, Plugins: { SemperLink: link, SemperKeys: keys } } } as unknown as Window;
}

describe("the phone app's bridge", () => {
  it("installs nothing in a browser", async () => {
    expect(await installCapacitorBridge({} as Window)).toBeUndefined();
    expect(await installCapacitorBridge(fakeWindow({}, {}, false))).toBeUndefined();
  });

  it("opens the mirror for a kept pairing, and says when there is none", async () => {
    const link = {
      paired: vi.fn().mockResolvedValueOnce({ paired: false }).mockResolvedValue({ paired: true, computer: "Studio Mac", daemonId: "d1", deviceId: "dev_1" }),
      startMirror: vi.fn().mockResolvedValue({ baseUrl: "http://127.0.0.1:50123", token: "t" }),
    };
    const win = fakeWindow(link, { canApprove: vi.fn().mockResolvedValue({ value: true }) }, true, "android");
    const phone = await installCapacitorBridge(win);
    expect(win.semperPhone).toBe(phone);
    expect(phone?.platform).toBe("android");
    expect(phone?.canApprove).toBe(true);
    // SemperLinkPlugin.scan refuses on Android: no camera scanner is built yet (DECISIONS 247).
    expect(phone?.canScan).toBe(false);
    expect(await phone!.link()).toBeUndefined();
    expect(link.startMirror).not.toHaveBeenCalled();
    expect(await phone!.link()).toEqual({ baseUrl: "http://127.0.0.1:50123", token: "t", daemonId: "d1", deviceId: "dev_1", computer: "Studio Mac" });
  });

  it("pairs with the check code shown, then stops listening", async () => {
    const remove = vi.fn();
    let codeListener: (e: { code: string }) => void = () => undefined;
    const link = {
      addListener: vi.fn(async (_e: string, cb: (e: { code: string }) => void) => {
        codeListener = cb;
        return { remove };
      }),
      pair: vi.fn(async () => {
        codeListener({ code: "482913" });
        return { computer: "Studio Mac", daemonId: "d1", deviceId: "dev_1" };
      }),
      startMirror: vi.fn().mockResolvedValue({ baseUrl: "http://127.0.0.1:1", token: "t" }),
    };
    const phone = await installCapacitorBridge(fakeWindow(link as unknown as SemperLinkPlugin, { canApprove: vi.fn().mockResolvedValue({ value: false }) }));
    const onCode = vi.fn();
    const l = await phone!.pair("semper://pair?v=1", onCode);
    expect(onCode).toHaveBeenCalledWith("482913");
    expect(link.pair).toHaveBeenCalledWith({ link: "semper://pair?v=1" });
    expect(l.deviceId).toBe("dev_1");
    expect(remove).toHaveBeenCalled();
    expect(phone?.canApprove).toBe(false);
  });

  it("says where the approval key lives, as the phone reports it", async () => {
    const tee = await installCapacitorBridge(fakeWindow({}, { canApprove: vi.fn().mockResolvedValue({ value: true, keyStore: "tee" }) }, true, "android"));
    expect(tee?.keyStore).toBe("tee");
    const older = await installCapacitorBridge(fakeWindow({}, { canApprove: vi.fn().mockResolvedValue({ value: true }) }));
    expect(older?.keyStore).toBeUndefined();
    const odd = await installCapacitorBridge(fakeWindow({}, { canApprove: vi.fn().mockResolvedValue({ value: true, keyStore: "cloud" }) }));
    expect(odd?.keyStore).toBeUndefined();
  });

  it("signs with the key behind Face ID, bytes as base64 both ways, and a cancel is SignCancelled", async () => {
    const signApproval = vi
      .fn()
      .mockResolvedValueOnce({ signature: btoa(String.fromCharCode(1, 2, 255)) })
      .mockRejectedValueOnce({ code: "SignCancelled", message: "User cancelled" })
      .mockRejectedValueOnce({ code: "NoKey", message: "This phone has no approval key. Pair it again." });
    const phone = await installCapacitorBridge(fakeWindow({}, { canApprove: vi.fn().mockResolvedValue({ value: true }), signApproval }));
    const sig = await phone!.signApproval(new Uint8Array([0, 128, 255]), "Approve");
    expect(Array.from(sig)).toEqual([1, 2, 255]);
    expect(signApproval).toHaveBeenCalledWith({ message: btoa(String.fromCharCode(0, 128, 255)), prompt: "Approve" });
    const cancelled = await phone!.signApproval(new Uint8Array([1]), "Approve").catch((e: unknown) => e);
    expect(signCancelled(cancelled)).toBe(true);
    const refused = await phone!.signApproval(new Uint8Array([1]), "Approve").catch((e: unknown) => e);
    expect(signCancelled(refused)).toBe(false);
    expect((refused as Error).message).toBe("This phone has no approval key. Pair it again.");
  });
});
