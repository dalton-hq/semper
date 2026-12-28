import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { ListOutputsRequestSchema } from "../gen/semper/v1/semper_pb";
import { demoData } from "./snapshot";
import { linksIn, nameOf } from "./outputs";
import { today } from "../test/build";

// The demo follows the daemon's rules (internal/fact links_test.go, internal/outputs outputs_test.go).
describe("linksIn", () => {
  it("names a link by its words and keeps its line as plain text", () => {
    expect(linksIn("1. **P1 Acme Ventures:** Dana asked [whether Thursday at 11:00 works](https://mail.google.com/mail/u/0/#all/1a03) and waits.")).toEqual([
      { url: "https://mail.google.com/mail/u/0/#all/1a03", title: "whether Thursday at 11:00 works", context: "P1 Acme Ventures: Dana asked whether Thursday at 11:00 works and waits." },
    ]);
  });

  it("gives a bare address no title, and reads it by host and path", () => {
    expect(linksIn("see https://a.example/x?token=1, and [github.com/org/x](https://github.com/org/x).")).toEqual([
      { url: "https://a.example/x?token=1", title: "", context: "see a.example/x, and github.com/org/x." },
      { url: "https://github.com/org/x", title: "", context: "see a.example/x, and github.com/org/x." },
    ]);
  });
});

describe("nameOf", () => {
  it.each([
    [{ url: "https://linear.app/d/issue/ENG-5173/move-the-nightly-report", title: "ENG-5173", receipt: false }, "ENG-5173: Move the nightly report"],
    [{ url: "https://github.com/example/site/issues/212", title: "#212", receipt: false }, "example/site#212"],
    [{ url: "https://x.com/intent/post?text=Asked%20in%20r%2Fsre", title: "open it on X", receipt: false }, "Asked in r/sre"],
    [{ url: "https://app.example.io/campaigns/review?approval_id=0c1d", title: "", receipt: false }, "app.example.io/campaigns/review"],
  ])("%o is %s", (row, want) => {
    expect(nameOf(row)).toBe(want);
  });
});

describe("ListOutputs on the demo source", () => {
  const data = demoData(today(9, 4));

  it("shows several tools across several agents", async () => {
    const res = await data.listOutputs(create(ListOutputsRequestSchema, {}));
    expect(new Set(res.outputs.map((o) => o.botKey)).size).toBeGreaterThanOrEqual(5);
    expect(res.facets.map((f) => f.key)).toEqual(expect.arrayContaining(["gmail", "linear", "github", "x", "linkedin", "googledocs", "slack"]));
    expect(res.outputs.some((o) => o.made) && res.outputs.some((o) => !o.made)).toBe(true);
  });

  it("finds the Linear issue about the scorer, Linear first", async () => {
    const res = await data.listOutputs(create(ListOutputsRequestSchema, { query: "the linear issue about scorer" }));
    expect(res.outputs.map((o) => o.title)).toEqual(["SEM-52: Pod restarts after the node upgrade", "SEM-57: Scorer looks at one pod twice"]);
  });

  it("keeps one agent's, in a facet, and counts every facet", async () => {
    const res = await data.listOutputs(create(ListOutputsRequestSchema, { botKey: "hermes:demo-social", facet: "x" }));
    expect(res.outputs.map((o) => o.host)).toEqual(["x.com", "x.com"]);
    expect(res.total).toBe(2);
    expect(res.facets.map((f) => `${f.label} ${f.count}`)).toEqual(["LinkedIn 2", "X 2", "Google Docs 1"]);
  });
});

describe("ListOutputs on the demo source: tool words", () => {
  it("finds X by its name as a whole word, never every address with an x", async () => {
    const res = await demoData(today(9, 4)).listOutputs(create(ListOutputsRequestSchema, { query: "x" }));
    expect(new Set(res.outputs.map((o) => o.host))).toEqual(new Set(["x.com"]));
  });
});
