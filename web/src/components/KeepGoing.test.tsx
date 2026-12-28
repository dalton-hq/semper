import { afterEach, describe, expect, it } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import {
  GetSnapshotResponseSchema,
  KeepGoingOff,
  MessageRole,
  MessageSchema,
  RunSchema,
  KeepGoingSchema,
  KeepGoingStepKind,
  KeepGoingStepState,
  type SetKeepGoingRequestSchema,
} from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);
const blog = "claude:demo-blog";

type SetCall = MessageInitShape<typeof SetKeepGoingRequestSchema>;

function recording(calls: SetCall[], o: { stuck?: boolean } = {}): SemperData {
  const base = demoData(now);
  return {
    ...base,
    async getSnapshot(req) {
      const s = await base.getSnapshot(req);
      if (!o.stuck) return s;
      // blog keeps going and its run stopped moving after the nudge.
      const stuck = create(KeepGoingSchema, {
        botKey: blog,
        on: true,
        cap: 10,
        timeZone: "UTC",
        startsToday: 2,
        stuckRunId: "run_1",
        stuckSince: timestampFromDate(new Date(now.getTime() - 5 * 60_000)),
      });
      return create(GetSnapshotResponseSchema, { ...s, keepGoing: s.keepGoing.map((k) => (k.botKey === blog ? stuck : k)) });
    },
    async setKeepGoing(req) {
      calls.push(req);
      return base.setKeepGoing(req);
    },
  };
}

function page(data: SemperData) {
  const history = createMemoryHistory({ initialEntries: [`/agent/${blog}`] });
  render(<App data={data} since={since} now={now} history={history} demo sendHoldMs={0} />);
}

const section = () => within(screen.getByRole("complementary", { name: /details$/ })).getByRole("region", { name: "Keep going" });

describe("Keep going", () => {
  afterEach(() => window.localStorage.clear());

  it("is off by default; the top bar opens Details at a confirm with the cap and what it does", async () => {
    const calls: SetCall[] = [];
    page(recording(calls));
    fireEvent.click(await screen.findByRole("button", { name: "Keep going" }));
    const kg = section();
    expect(within(kg).getByText("Off")).toBeTruthy();
    expect(within(kg).getByText(/^When blog finishes a run, Semper starts its next task/)).toBeTruthy();
    expect(within(kg).getByText(/Up to 10 a day, 2 minutes apart\.$/)).toBeTruthy();
    expect(within(kg).getByText("If a run stops moving for 30 minutes, Semper nudges it once. Approvals always wait for you.")).toBeTruthy();
    const cap = within(kg).getByLabelText("Starts a day, at most") as HTMLInputElement;
    expect(cap.value).toBe("10");
    // Nothing is sent before the click.
    expect(calls).toHaveLength(0);

    fireEvent.change(cap, { target: { value: "0" } });
    expect(within(kg).getByText("Pick a number from 1 to 50.")).toBeTruthy();
    expect((within(kg).getByRole("button", { name: "Turn it on" }) as HTMLButtonElement).disabled).toBe(true);

    fireEvent.change(cap, { target: { value: "4" } });
    fireEvent.click(within(kg).getByRole("button", { name: "Turn it on" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0]).toMatchObject({ botKey: blog, on: true, cap: 4 });
    expect(calls[0]?.timeZone).toBeTruthy();
    await waitFor(() => expect(within(section()).getByText("On. 0 of 4 starts today.")).toBeTruthy());
    expect(screen.getByRole("button", { name: "Keep going: on" }).getAttribute("aria-pressed")).toBe("true");
  });

  it("turns off in one click from the top bar, and Cancel sends nothing", async () => {
    const calls: SetCall[] = [];
    page(recording(calls));
    fireEvent.click(await screen.findByRole("button", { name: "Keep going" }));
    fireEvent.click(within(section()).getByRole("button", { name: "Cancel" }));
    expect(calls).toHaveLength(0);
    fireEvent.click(within(section()).getByRole("button", { name: "Turn on" }));
    fireEvent.click(within(section()).getByRole("button", { name: "Turn it on" }));
    await screen.findByRole("button", { name: "Keep going: on" });

    fireEvent.click(screen.getByRole("button", { name: "Keep going: on" }));
    await waitFor(() => expect(calls).toHaveLength(2));
    expect(calls[1]).toMatchObject({ botKey: blog, on: false });
    await screen.findByRole("button", { name: "Keep going" });
  });

  it("shows a stuck run as a stuck light, in the top bar and in Details", async () => {
    page(recording([], { stuck: true }));
    const words = await screen.findByText("Stuck: no progress after a nudge");
    expect(words.getAttribute("data-tone")).toBe("alert");
    expect(screen.getByRole("button", { name: "Keep going: stuck" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Details" }));
    expect(within(section()).getByText(/^Stuck since \d\d:\d\d: no progress after a nudge\. Semper sends nothing more for this run\.$/)).toBeTruthy();
  });
});

describe("What Keep going sent, in the thread", () => {
  it("marks it as Semper's, with why, and shows its own note", async () => {
    const demo = demoData(now);
    const opened = timestampFromDate(new Date(now.getTime() - 10 * 60_000));
    const run = create(RunSchema, { id: "run_kg", botKey: blog, openedAt: opened, summary: "Drafted the post" });
    const data: SemperData = {
      ...demo,
      async listRuns(req, opts) {
        const res = await demo.listRuns(req, opts);
        if (req.botKey === blog) res.runs = [run, ...res.runs];
        return res;
      },
      async getRun(req, opts) {
        if (req.runId !== "run_kg") return demo.getRun(req, opts);
        const res = await demo.getRun({ ...req, runId: (await demo.listRuns({ botKey: blog })).runs[0]!.id }, opts);
        res.run = run;
        res.messages = [
          create(MessageSchema, {
            entryId: "m_kg",
            runId: "run_kg",
            role: MessageRole.USER,
            text: "Go ahead with this task: Write the launch post.",
            keepGoing: KeepGoingStepKind.START,
            at: opened,
          }),
          create(MessageSchema, {
            entryId: "m_note",
            runId: "run_kg",
            role: MessageRole.SYSTEM,
            text: "Kept going 10 times today. Starts again tomorrow, or raise the cap.",
            keepGoing: KeepGoingStepKind.NOTE,
            at: opened,
          }),
        ];
        return res;
      },
    };
    page(data);
    expect(await screen.findByText("Semper sent this. Keep going: next task")).toBeTruthy();
    expect(await screen.findByText("Keep going: Kept going 10 times today. Starts again tomorrow, or raise the cap.")).toBeTruthy();
  });
});

describe("Keep going's words", () => {
  it("says why it is off after Stop, and what step comes next", async () => {
    const { keepGoingState, stepWords } = await import("../lib/keepGoing");
    const k = create(KeepGoingSchema, { botKey: blog, cap: 10, off: KeepGoingOff.STOP });
    expect(keepGoingState(k, "blog")).toBe("Off: you stopped blog.");
    const step = { kind: KeepGoingStepKind.SUGGEST, state: KeepGoingStepState.READY };
    expect(stepWords(create(KeepGoingSchema, { step }).step, "blog")).toBe("Next: ask blog for tasks now.");
  });
});
