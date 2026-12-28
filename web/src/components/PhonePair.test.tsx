import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { PhonePair } from "./PhonePair";
import type { PhoneLink, SemperPhone } from "../lib/phone";

const link: PhoneLink = { baseUrl: "http://127.0.0.1:50123", token: "t", daemonId: "d1", deviceId: "dev_1", computer: "Studio Mac" };

function fakePhone(over: Partial<SemperPhone> = {}): SemperPhone {
  return {
    platform: "ios",
    canApprove: true,
    canScan: true,
    link: vi.fn(async () => undefined),
    scan: vi.fn(async () => "semper://pair?v=1"),
    pair: vi.fn(),
    signApproval: vi.fn(),
    forget: vi.fn(),
    ...over,
  };
}

describe("The phone before it pairs", () => {
  it("scans the code, shows the check code to compare, and says when the computer paired it", async () => {
    let finish: (l: PhoneLink) => void = () => undefined;
    const pair = vi.fn((_link: string, onCode: (code: string) => void) => {
      onCode("482913");
      return new Promise<PhoneLink>((r) => (finish = r));
    });
    const onPaired = vi.fn();
    render(<PhonePair phone={fakePhone({ pair })} onPaired={onPaired} />);
    fireEvent.click(screen.getByRole("button", { name: "Scan the code" }));
    const check = await screen.findByRole("group", { name: "Check code" });
    expect(check.textContent).toContain("482 913");
    expect(check.textContent).toContain("Check that your computer shows this same code, then click Pair there.");
    expect(pair.mock.calls[0]![0]).toBe("semper://pair?v=1");
    finish(link);
    expect(await screen.findByText("Paired with Studio Mac.")).toBeTruthy();
    expect(onPaired).toHaveBeenCalledWith(link);
  });

  it("takes a pasted link, and says what went wrong in the phone's words", async () => {
    const pair = vi.fn(async () => {
      throw new Error("The code expired. Start pairing again on the computer.");
    });
    render(<PhonePair phone={fakePhone({ pair })} onPaired={vi.fn()} />);
    fireEvent.change(screen.getByLabelText("Or paste the link the computer shows"), { target: { value: "  semper://pair?v=1&x  " } });
    fireEvent.click(screen.getByRole("button", { name: "Pair" }));
    expect(await screen.findByRole("alert")).toHaveProperty("textContent", "The code expired. Start pairing again on the computer.");
    await waitFor(() => expect(pair).toHaveBeenCalledWith("semper://pair?v=1&x", expect.any(Function)));
    expect(screen.getByRole("button", { name: "Scan the code" })).toBeTruthy();
  });

  it("offers no scan where the phone cannot scan yet: the pasted link is the way (DECISIONS 247)", async () => {
    const scan = vi.fn();
    render(<PhonePair phone={fakePhone({ platform: "android", canScan: false, scan })} onPaired={vi.fn()} />);
    expect(screen.queryByRole("button", { name: "Scan the code" })).toBeNull();
    expect(screen.getByText(/click Pair a phone, then Show the link instead\. Paste that link below\./)).toBeTruthy();
    expect(screen.queryByText(/Scan the code it shows/)).toBeNull();
    expect(screen.getByLabelText("Paste the link the computer shows")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Pair" }).className).toContain("button-primary");
    expect(scan).not.toHaveBeenCalled();
  });

  it("does nothing when the camera is closed, and says a phone without Face ID cannot answer asks", async () => {
    const pair = vi.fn();
    render(<PhonePair phone={fakePhone({ pair, canApprove: false, scan: vi.fn(async () => undefined) })} onPaired={vi.fn()} />);
    expect(screen.getByText(/Without one it can read and send only\./)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Scan the code" }));
    await Promise.resolve();
    expect(pair).not.toHaveBeenCalled();
  });

  it("says plainly when this phone keeps its approval key outside StrongBox", () => {
    const { unmount } = render(<PhonePair phone={fakePhone({ platform: "android", keyStore: "tee" })} onPaired={vi.fn()} />);
    expect(screen.getByText("Degraded")).toBeTruthy();
    expect(screen.getByText("This phone has no StrongBox chip, so its approval key is kept in the processor's secure area instead.")).toBeTruthy();
    unmount();
    render(<PhonePair phone={fakePhone({ platform: "android", keyStore: "strongbox" })} onPaired={vi.fn()} />);
    expect(screen.queryByText("Degraded")).toBeNull();
  });

  it("shows why the camera could not open, and keeps the pasted link as the way in", async () => {
    const scan = vi.fn(async () => {
      throw new Error("This phone cannot scan yet. Paste the link instead.");
    });
    render(<PhonePair phone={fakePhone({ scan })} onPaired={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "Scan the code" }));
    expect(await screen.findByRole("alert")).toHaveProperty("textContent", "This phone cannot scan yet. Paste the link instead.");
    expect(screen.getByLabelText("Or paste the link the computer shows")).toBeTruthy();
  });
});
