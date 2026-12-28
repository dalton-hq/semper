import { afterEach, describe, expect, it } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import type { SemperData } from "../lib/data";
import { today } from "../test/build";

// The box's mode (DECISIONS 120): a quiet icon button opens the mode menu, and
// a chip shows only a mode the box is not in by default, with a way back.

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

afterEach(() => window.localStorage.clear());

function renderAt(path: string, data: SemperData = demoData(now)) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return render(<App data={data} since={since} now={now} history={history} demo sendHoldMs={0} />);
}

async function box(): Promise<HTMLTextAreaElement> {
  return (await screen.findByRole("textbox", { name: /^Message/ })) as HTMLTextAreaElement;
}

function line(el: HTMLElement): string {
  return document.getElementById(el.getAttribute("aria-describedby")!)?.textContent ?? "";
}

function type(el: HTMLTextAreaElement, value: string) {
  fireEvent.change(el, { target: { value, selectionStart: value.length, selectionEnd: value.length } });
}

function modeButton(): HTMLButtonElement {
  return screen.getByRole("button", { name: /^Mode: .*\. Change mode$/ }) as HTMLButtonElement;
}

/** The chip for a mode the box is not in by default, if any. */
function chip(): HTMLElement | null {
  return document.querySelector(".mode-chip");
}

function choose(name: string) {
  fireEvent.click(modeButton());
  fireEvent.click(within(screen.getByRole("menu", { name: "Mode" })).getByRole("menuitemradio", { name }));
}

describe("The mode button", () => {
  it("is a quiet icon button, named and titled with the mode, and shows no chip for Send to the picked agent", async () => {
    renderAt("/new");
    const el = await box();
    const b = modeButton();
    expect(b.getAttribute("aria-label")).toBe("Mode: Send. Change mode");
    expect(b.title).toBe("Mode: Send. Change mode");
    expect(b.textContent).toBe("");
    expect(b.querySelector("svg")).toBeTruthy();
    expect(chip()).toBeNull();
    expect(line(el)).toBe("Sends to blog in Claude now. 1 run.");
  });

  it("shows no chip for Ask Semper when no agent is picked", async () => {
    renderAt("/");
    await screen.findByRole("textbox", { name: /ask Semper/i });
    expect(modeButton().getAttribute("aria-label")).toBe("Mode: Ask Semper. Change mode");
    expect(chip()).toBeNull();
  });

  it("opens the menu with every mode, each with its slash word where it has one", async () => {
    renderAt("/new");
    await box();
    fireEvent.click(modeButton());
    const menu = screen.getByRole("menu", { name: "Mode" });
    const items = within(menu).getAllByRole("menuitemradio");
    expect(items.map((i) => i.querySelector(".mode-item-name")?.textContent)).toEqual(["Ask Semper", "Send", "Pin a note", "Send to everyone"]);
    expect(items.map((i) => i.querySelector(".mode-slash")?.textContent ?? "")).toEqual(["/ask", "/send", "/note", ""]);
    // The name is the mode; the slash word is its description.
    expect(within(menu).getByRole("menuitemradio", { name: "Pin a note" }).getAttribute("aria-checked")).toBe("false");
    expect(within(menu).getByRole("menuitemradio", { name: "Send" }).getAttribute("aria-checked")).toBe("true");
    expect(document.activeElement).toBe(within(menu).getByRole("menuitemradio", { name: "Send" }));
  });

  it("reaches every mode, shows a mode that is not the default as a chip, and goes back from it", async () => {
    renderAt("/new");
    const el = await box();

    choose("Pin a note");
    expect(chip()?.querySelector(".mode-chip-name")?.textContent).toBe("Pin a note");
    expect(line(el)).toBe("Pins a note for blog. Nothing is sent now. Each agent gets it with your next message to it.");
    expect(modeButton().getAttribute("aria-label")).toBe("Mode: Pin a note. Change mode");
    fireEvent.click(screen.getByRole("button", { name: "Back to Send" }));
    expect(chip()).toBeNull();
    expect(line(el)).toBe("Sends to blog in Claude now. 1 run.");
    // The chip went away under the pointer: the box keeps the focus.
    expect(document.activeElement).toBe(el);

    choose("Send to everyone");
    expect(chip()?.querySelector(".mode-chip-name")?.textContent).toBe("Send to everyone");
    expect(line(el)).toBe("Sends to all 7 agents after a review. 7 runs.");

    choose("Ask Semper");
    expect(chip()?.querySelector(".mode-chip-name")?.textContent).toBe("Ask Semper");
    expect(line(el)).toBe("Semper answers from what it has seen. No agent is woken.");

    choose("Send");
    expect(chip()).toBeNull();
    expect(line(el)).toBe("Sends to blog in Claude now. 1 run.");
  });

  it("follows the slash words, and Back takes the word out of the text", async () => {
    renderAt("/new");
    const el = await box();
    type(el, "/note Freeze deploys until Monday");
    expect(chip()?.querySelector(".mode-chip-name")?.textContent).toBe("Pin a note");
    expect(line(el)).toMatch(/^Pins a note for blog\./);
    fireEvent.click(screen.getByRole("button", { name: "Back to Send" }));
    expect(el.value).toBe("Freeze deploys until Monday");
    expect(chip()).toBeNull();
    expect(line(el)).toBe("Sends to blog in Claude now. 1 run.");

    type(el, "/send hello");
    expect(chip()).toBeNull();
  });

  it("shows Send as a chip in the box above the Inbox, where no agent is picked", async () => {
    renderAt("/");
    const el = (await screen.findByRole("textbox", { name: /ask Semper/i })) as HTMLTextAreaElement;
    type(el, "/send hello");
    expect(chip()?.querySelector(".mode-chip-name")?.textContent).toBe("Send");
    expect(line(el)).toBe("Pick an agent to send to. Without one, Enter asks Semper.");
    fireEvent.click(screen.getByRole("button", { name: "Back to Ask Semper" }));
    expect(el.value).toBe("hello");
    expect(line(el)).toBe("Semper answers from what it has seen. No agent is woken.");
  });
});
