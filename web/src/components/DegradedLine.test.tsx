import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { DegradedLine } from "./DegradedLine";
import { ProviderHealth, provider, today } from "../test/build";

describe("DegradedLine", () => {
  it("shows nothing when every provider is fine", () => {
    const { container } = render(<DegradedLine providers={[provider(ProviderHealth.OK, today(9))]} />);
    expect(container.textContent).toBe("");
  });

  it("leaves sleeping agents out: asleep is not a problem", () => {
    const { container } = render(<DegradedLine providers={[provider(ProviderHealth.ASLEEP, today(9), { reason: "asleep" })]} />);
    expect(container.textContent).toBe("");
  });

  it("says what failed and what to do", () => {
    render(<DegradedLine providers={[provider(ProviderHealth.AUTH_EXPIRED, today(9))]} />);
    expect(screen.getByText("Hermes refused Semper's key. Connect again with API_SERVER_KEY from ~/.hermes/.env.")).toBeTruthy();
  });

  it("names the reason when a provider is degraded", () => {
    render(<DegradedLine providers={[provider(ProviderHealth.DEGRADED, today(9), { reason: "gap" })]} />);
    expect(screen.getByText("Hermes history may be incomplete. Semper keeps reading.")).toBeTruthy();
  });

  it("disables Retry until it can send one, then sends it", () => {
    const { rerender } = render(<DegradedLine providers={[provider(ProviderHealth.DISCONNECTED, today(9))]} />);
    const retry = screen.getByRole("button", { name: "Retry" }) as HTMLButtonElement;
    expect(retry.disabled).toBe(true);
    const onRetry = vi.fn();
    rerender(<DegradedLine providers={[provider(ProviderHealth.DISCONNECTED, today(9))]} onRetry={onRetry} />);
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(onRetry).toHaveBeenCalledWith("hermes");
  });
});
