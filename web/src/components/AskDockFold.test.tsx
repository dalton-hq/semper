import { afterEach, describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { timestampDate, timestampFromDate } from "@bufbuild/protobuf/wkt";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { AskSchema, InterruptSchema } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { today } from "../test/build";

// The ask docked over the composer folds to one line (DECISIONS 120).

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

afterEach(() => window.localStorage.clear());

function renderAt(path: string, data: SemperData = demoData(now)) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return { history, ...render(<App data={data} since={since} now={now} history={history} demo />) };
}

function dock(name = "social asks"): Promise<HTMLElement> {
  return screen.findByRole("region", { name });
}

function toggle(d: HTMLElement): HTMLButtonElement {
  return within(d).getByRole("button", { name: "Show the whole ask" }) as HTMLButtonElement;
}

/** social with a second ask, newer than the first. */
function twoAsks(): SemperData {
  const demo = demoData(now);
  return {
    ...demo,
    async getSnapshot(req, opts) {
      const snap = await demo.getSnapshot(req, opts);
      const first = snap.interrupts.find((i) => i.botKey === "hermes:demo-social" && i.ask);
      if (first?.ask && first.createdAt) {
        snap.interrupts.push(
          create(InterruptSchema, {
            ...first,
            id: "demo-int-social-ask-2",
            createdAt: timestampFromDate(new Date(timestampDate(first.createdAt).getTime() + 60_000)),
            ask: create(AskSchema, { ...first.ask, entryId: "demo-social-1-e9", prompt: "Post it on X too?" }),
          }),
        );
      }
      return snap;
    },
  };
}

describe("The docked ask folds", () => {
  it("brings Undo into view when a key answers a long draft", async () => {
    renderAt("/agent/hermes:demo-social");
    const d = await dock();
    const scrolled: Element[] = [];
    const original = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function () {
      scrolled.push(this);
    };
    try {
      fireEvent.keyDown(document.body, { key: "1" });
      const undo = within(d).getByRole("button", { name: "Undo" });
      expect(scrolled.some((el) => el.contains(undo))).toBe(true);
      fireEvent.click(undo);
    } finally {
      Element.prototype.scrollIntoView = original;
    }
  });

  it("opens whole, and its fold button says so and points at what it hides", async () => {
    renderAt("/agent/hermes:demo-social");
    const d = await dock();
    const t = toggle(d);
    expect(t.getAttribute("aria-expanded")).toBe("true");
    expect(t.title).toBe("Collapse");
    const body = document.getElementById(t.getAttribute("aria-controls")!)!;
    expect(body).toBeTruthy();
    expect(d.contains(body)).toBe(true);
    expect(body.hidden).toBe(false);
    expect(within(body).getByRole("group", { name: "Answers" })).toBeTruthy();
  });

  it("folds to one line: its light, the agent, what it asks; and keeps the focus on the button", async () => {
    renderAt("/agent/hermes:demo-social");
    const d = await dock();
    const t = toggle(d);
    t.focus();
    fireEvent.click(t);
    expect(t.getAttribute("aria-expanded")).toBe("false");
    expect(t.title).toBe("Expand");
    expect(document.activeElement).toBe(t);
    const body = document.getElementById(t.getAttribute("aria-controls")!)!;
    expect(body.hidden).toBe(true);
    expect(d.getAttribute("data-folded")).toBe("true");
    const head = d.querySelector(".ask-dock-head")!;
    expect(head.querySelector('.light-shape[data-state="needs"]')).toBeTruthy();
    expect(head.querySelector(".ask-dock-agent")?.textContent).toBe("social");
    expect(head.querySelector(".ask-dock-prompt")?.textContent).toBe("Publish the weekly changelog post to the company page?");
    // One ask: no count.
    expect(head.querySelector(".ask-dock-count")).toBeNull();
    fireEvent.click(t);
    expect(body.hidden).toBe(false);
    expect(document.activeElement).toBe(t);
  });

  it("says how many asks wait while folded, when more than one does", async () => {
    renderAt("/agent/hermes:demo-social", twoAsks());
    const d = await dock();
    await waitFor(() => expect(d.querySelector(".ask-dock-count")?.textContent).toBe("1 of 2"));
    fireEvent.click(toggle(d));
    expect(d.querySelector(".ask-dock-count")?.textContent).toBe("2 asks wait");
  });

  it("ignores number keys while folded, from the page and inside the dock", async () => {
    renderAt("/agent/hermes:demo-social");
    const d = await dock();
    fireEvent.click(toggle(d));
    fireEvent.keyDown(document.body, { key: "1" });
    d.focus();
    fireEvent.keyDown(d, { key: "2" });
    fireEvent.keyDown(d, { key: "s" });
    expect(within(d).queryByText(/in \d s/)).toBeNull();
    // Open again, the keys answer.
    fireEvent.click(toggle(d));
    fireEvent.keyDown(document.body, { key: "1" });
    expect(within(d).getByText("Answering in 5 s")).toBeTruthy();
  });

  it("remembers the fold per ask while the tab is open, and another ask opens whole", async () => {
    const { history } = renderAt("/agent/hermes:demo-social", demoData(now, { everyAsk: true }));
    fireEvent.click(toggle(await dock()));

    // research's ask was never folded: it opens whole.
    act(() => history.push("/agent/hermes:demo-research"));
    expect(toggle(await dock("research asks")).getAttribute("aria-expanded")).toBe("true");

    // Back on social's thread: still folded.
    act(() => history.push("/agent/hermes:demo-social"));
    expect(toggle(await dock()).getAttribute("aria-expanded")).toBe("false");
  });

  it("opens again when Answer below in the thread brings you to it", async () => {
    renderAt("/agent/hermes:demo-social");
    const d = await dock();
    fireEvent.click(toggle(d));
    const record = await waitFor(() => {
      const r = document.getElementById("ask-demo-social-1-e2");
      expect(r).toBeTruthy();
      return r!;
    });
    fireEvent.click(within(record).getByRole("button", { name: "Answer below" }));
    expect(toggle(screen.getByRole("region", { name: "social asks" })).getAttribute("aria-expanded")).toBe("true");
  });
});
