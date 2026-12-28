import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { MessageRole, MessageSchema, RunSchema, RunUsageSchema, ToolStepSchema } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);
const BUILDER = "claude:demo-builder";

function renderAt(path: string, data: SemperData = demoData(now, { everyAsk: true })) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return render(<App data={data} since={since} now={now} history={history} demo />);
}

function nightly(): HTMLElement {
  const run = document.getElementById("run-demo-builder-1");
  if (!run) throw new Error("no nightly run");
  return run;
}

describe("A run's work (DECISIONS 215 to 217)", () => {
  it("folds a run's tool calls into one line under its divider, with its tokens, and opens to the steps", async () => {
    renderAt(`/agent/${BUILDER}`);
    await screen.findByText("Nightly build passed: 214 tests, no failures.", { selector: ".prose *" });
    const run = nightly();
    const line = within(run).getByText("Worked 4 min, 3 steps. About 30,700 tokens");
    const fold = line.closest("details")!;
    expect(fold.open).toBe(false);
    // The notes it holds leave the flow; the person's words and the agent's stay.
    expect(within(run).queryByText(/^Note: Used bash/)).toBeNull();
    expect(within(run).getByText("Run the nightly build and post a summary.")).toBeTruthy();
    fireEvent.click(line);
    const steps = within(run).getByRole("list", { name: "Steps" });
    const rows = within(steps).getAllByRole("listitem");
    expect(rows.map((r) => r.querySelector(".run-step-tool")?.textContent)).toEqual(["read", "bash", "bash"]);
    expect(rows[1]!.querySelector(".run-step-target")?.textContent).toBe("npm ci && npm run build");
    expect(within(run).getByText("Tokens: 17,600 in, 830 out, 12,288 read from cache")).toBeTruthy();
  });

  it("names the routine that started a run in its divider", async () => {
    renderAt(`/agent/${BUILDER}`);
    await screen.findByText("Nightly build passed: 214 tests, no failures.", { selector: ".prose *" });
    expect(within(nightly()).getByText("Scheduled: Nightly build", { selector: ".run-trigger" })).toBeTruthy();
  });

  it("ends the thread with the next scheduled run, and says nothing for an agent with none", async () => {
    const { unmount } = renderAt(`/agent/${BUILDER}`);
    expect((await screen.findByText(/^Next: Nightly build /)).className).toBe("thread-next");
    unmount();
    renderAt("/agent/claude:demo-blog");
    await screen.findByText("Opened the pull request.");
    expect(document.querySelector(".thread-next")).toBeNull();
  });

  it("shows no line for a run whose provider shared no step and no count", async () => {
    renderAt("/agent/claude:demo-blog");
    await screen.findByText("Opened the pull request.");
    expect(document.querySelector(".run-work")).toBeNull();
  });

  it("shows the counts alone, a line that does not open, when there are no steps", async () => {
    const demo = demoData(now, { everyAsk: true });
    const data: SemperData = {
      ...demo,
      async listRuns(req, opts) {
        const res = await demo.listRuns(req, opts);
        res.runs = res.runs.map((r) => (r.id === "demo-builder-2" ? create(RunSchema, { ...r, usage: create(RunUsageSchema, { inputTokens: 900n, outputTokens: 40n }) }) : r));
        return res;
      },
    };
    renderAt(`/agent/${BUILDER}`, data);
    const line = await screen.findByText("About 940 tokens");
    expect(line.closest("details")).toBeNull();
    expect(line.closest(".run-work-plain")).toBeTruthy();
  });

  it("never folds an ask or the agent's words, even when they carry steps", async () => {
    const demo = demoData(now, { everyAsk: true });
    const data: SemperData = {
      ...demo,
      async getRun(req, opts) {
        const res = await demo.getRun(req, opts);
        res.messages = res.messages.map((m) =>
          m.role === MessageRole.BOT ? create(MessageSchema, { ...m, steps: [create(ToolStepSchema, { tool: "web_search", target: "bundlers", callId: "x1" })] }) : m,
        );
        return res;
      },
    };
    renderAt(`/agent/${BUILDER}`, data);
    expect(await screen.findByText("Reading the release notes of all three first. This one takes a while.")).toBeTruthy();
    expect(screen.getByText("1 step so far")).toBeTruthy();
  });

  it("totals the tokens an agent's runs reported in Details, and says nothing for one that reported none", async () => {
    renderAt(`/agent/${BUILDER}`);
    fireEvent.click(await screen.findByRole("button", { name: "Details" }));
    const facts = await screen.findByRole("list", { name: "Facts" });
    expect(await within(facts).findByText("About 30,700 in 7 days, 30,700 in 30 days")).toBeTruthy();
  });
});

describe("Search in a thread (DECISIONS 214)", () => {
  it("opens on ⌘F, lists matches newest first with the words in bold, and closes on Escape", async () => {
    renderAt(`/agent/${BUILDER}`);
    await screen.findByText("Nightly build passed: 214 tests, no failures.", { selector: ".prose *" });
    fireEvent.keyDown(window, { key: "f", metaKey: true });
    const box = await screen.findByRole("combobox", { name: "Search builder's thread" });
    expect(document.activeElement).toBe(box);
    fireEvent.change(box, { target: { value: "nightly" } });
    const list = await screen.findByRole("listbox", { name: "Matches" });
    const hits = await within(list).findAllByRole("option");
    expect(hits.length).toBeGreaterThan(0);
    expect(hits[0]!.querySelector("mark")?.textContent).toBe("Nightly");
    expect(hits[0]!.getAttribute("aria-selected")).toBe("true");
    fireEvent.keyDown(box, { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("combobox", { name: "Search builder's thread" })).toBeNull());
  });

  it("opens from the top bar, takes Details' place, and Enter shows the message in the thread", async () => {
    renderAt(`/agent/${BUILDER}`);
    await screen.findByText("Nightly build passed: 214 tests, no failures.", { selector: ".prose *" });
    fireEvent.click(screen.getByRole("button", { name: "Details" }));
    expect(screen.getByRole("complementary", { name: "builder details" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Search this thread (⌘F)" }));
    expect(screen.queryByRole("complementary", { name: "builder details" })).toBeNull();
    const box = screen.getByRole("combobox", { name: "Search builder's thread" });
    fireEvent.change(box, { target: { value: "214 tests" } });
    await within(screen.getByRole("listbox", { name: "Matches" })).findAllByRole("option");
    fireEvent.keyDown(box, { key: "Enter" });
    await waitFor(() => expect(document.querySelector("[data-found]")?.textContent).toContain("214 tests"));
  });

  it("opens the work line to show a step it found there", async () => {
    renderAt(`/agent/${BUILDER}`);
    await screen.findByText("Nightly build passed: 214 tests, no failures.", { selector: ".prose *" });
    fireEvent.keyDown(window, { key: "f", ctrlKey: true });
    const box = await screen.findByRole("combobox", { name: "Search builder's thread" });
    fireEvent.change(box, { target: { value: "read finished" } });
    const [hit] = await within(await screen.findByRole("listbox", { name: "Matches" })).findAllByRole("option");
    expect(hit!.textContent).toMatch(/^Note/);
    fireEvent.click(hit!);
    await waitFor(() => expect(within(nightly()).getByText("Worked 4 min, 3 steps. About 30,700 tokens").closest("details")!.open).toBe(true));
    expect(document.querySelector("[data-found]")?.querySelector(".run-step-tool")?.textContent).toBe("read");
  });

  it("says when nothing matches", async () => {
    renderAt(`/agent/${BUILDER}`);
    await screen.findByText("Nightly build passed: 214 tests, no failures.", { selector: ".prose *" });
    fireEvent.keyDown(window, { key: "f", metaKey: true });
    fireEvent.change(await screen.findByRole("combobox", { name: "Search builder's thread" }), { target: { value: "zebra" } });
    expect(await screen.findByText("Nothing in builder's thread has these words.")).toBeTruthy();
  });
});
