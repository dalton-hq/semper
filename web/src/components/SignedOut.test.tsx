import { act, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { SemperDesktop } from "../lib/desktop";
import { SIGNED_IN } from "../lib/session";
import { SignedOut } from "./SignedOut";

afterEach(() => {
  delete window.semperDesktop;
});

describe("a page that is not signed in (DECISIONS 373)", () => {
  it("says how, and goes on once another tab signed in", () => {
    const onSignedIn = vi.fn();
    render(<SignedOut onSignedIn={onSignedIn} />);
    expect(screen.getByRole("main").textContent).toContain("In a terminal, run semper open.");
    act(() => void window.dispatchEvent(new StorageEvent("storage", { key: "semper.theme", newValue: "dark" })));
    expect(onSignedIn).not.toHaveBeenCalled();
    act(() => void window.dispatchEvent(new StorageEvent("storage", { key: SIGNED_IN, newValue: "k" })));
    expect(onSignedIn).toHaveBeenCalledTimes(1);
  });

  it("asks the desktop app to sign in, with nothing to type", () => {
    const signIn = vi.fn();
    window.semperDesktop = { notify: vi.fn(), onOpen: () => () => {}, signIn } satisfies SemperDesktop;
    render(<SignedOut />);
    expect(signIn).toHaveBeenCalledTimes(1);
    expect(screen.queryByText("semper open")).toBeNull();
  });
});
