import { afterEach, describe, expect, it } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { today } from "../test/build";

// Settings, Rules (DECISIONS 205): every platform's rules, read only.

const now = today(9, 4);

afterEach(() => window.localStorage.clear());

async function openRules(notConnected: string[] = []) {
  const history = createMemoryHistory({ initialEntries: ["/settings"] });
  render(<App data={demoData(now, { everyAsk: true, notConnected })} since={new Date(now.getTime() - 7 * 86_400_000)} now={now} history={history} demo />);
  const dialog = await screen.findByRole("dialog", { name: "Settings" });
  fireEvent.click(within(dialog).getByRole("tab", { name: "Rules" }));
  return dialog;
}

describe("Rules", () => {
  it("names every platform, says where its rules live, and links there", async () => {
    const dialog = await openRules(["hermes", "claude", "rakazo"]);
    // Claude Managed Agents and Rakazo fold under More platforms while they are not connected (DECISIONS 280, 405).
    fireEvent.click(await within(dialog).findByRole("button", { name: "More platforms (2)" }));
    // Connections' names (DECISIONS 245).
    for (const name of ["Grok Bot", "Hermes Agent", "Claude Managed Agents", "Claude Duet", "OpenAI dots", "Meta Muse", "Rakazo"]) {
      expect(await within(dialog).findByRole("region", { name })).toBeTruthy();
    }
    const grok = within(dialog).getByRole("region", { name: "Grok Bot" });
    expect(within(grok).getByText(/Auto Review on by default\. Semper cannot read them\./)).toBeTruthy();
    expect(within(grok).getByRole("link", { name: "How Grok Bot asks" }).getAttribute("href")).toBe("https://docs.grok.com/grok-bot/approvals-security-and-privacy");
    expect(within(grok).queryByText(/Not connected/)).toBeNull();
    const hermes = within(dialog).getByRole("region", { name: "Hermes Agent" });
    expect(within(hermes).getByText(/Not connected/)).toBeTruthy();
    expect(within(dialog).getByText(/never changes them/)).toBeTruthy();
  });

  it("lists a Claude agent's own rules, with the platform's defaults marked", async () => {
    const dialog = await openRules();
    const claude = await within(dialog).findByRole("region", { name: "Claude Managed Agents" });
    expect(await within(claude).findByText("builder")).toBeTruthy();
    expect(within(claude).getAllByText("bash").length).toBeGreaterThan(0);
    expect(within(claude).getAllByText("Asks you every time").length).toBeGreaterThan(0);
    expect(within(claude).getAllByText("Runs without asking (the default)").length).toBeGreaterThan(0);
  });
});
