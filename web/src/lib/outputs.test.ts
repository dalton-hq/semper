import { describe, expect, it } from "vitest";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { OutputSchema, type Output } from "../gen/semper/v1/semper_pb";
import { facetMark, outputMeta, splitMade } from "./outputs";

function out(o: MessageInitShape<typeof OutputSchema>): Output {
  return create(OutputSchema, { botKey: "hermes:review", runId: "r1", runs: 1, at: timestampFromDate(new Date(2026, 10, 16, 9, 12)), ...o });
}

describe("outputMeta", () => {
  it.each([
    ["a link: its host", out({ kind: "link", host: "mail.google.com", url: "https://mail.google.com/mail/u/0/#all/1" }), "mail.google.com"],
    ["a link in several runs", out({ kind: "link", host: "mail.google.com", url: "https://mail.google.com/mail/u/0/#all/1", runs: 3 }), "mail.google.com, in 3 runs"],
    ["a report's kind", out({ kind: "github_pr", host: "github.com", url: "https://github.com/o/r/pull/7", made: true }), "Pull request on github.com"],
    ["a drafted post", out({ kind: "draft_post", host: "x.com", url: "https://x.com/intent/post?text=Hi", made: true }), "Post drafted for X"],
    // A report picks its own kind: one that is no page or post of X says where it goes.
    ["a page a report names elsewhere", out({ kind: "page", host: "hub.com", url: "https://hub.com/login", made: true }), "Page on hub.com"],
    ["a post a report names elsewhere", out({ kind: "draft_post", host: "hub.com", url: "https://hub.com/x.com", made: true }), "Draft post on hub.com"],
  ])("%s", (_, o, want) => {
    expect(outputMeta(o)).toBe(want);
  });
});

describe("splitMade", () => {
  it("keeps made things apart, each newest first as given", () => {
    const a = out({ url: "a", made: true });
    const b = out({ url: "b" });
    const c = out({ url: "c", made: true });
    expect(splitMade([a, b, c])).toEqual({ made: [a, c], linked: [b] });
  });
});

describe("facetMark", () => {
  it.each([
    ["gmail", { tool: "gmail" }],
    ["linkedin", { tool: "linkedin" }],
    // A site Semper has no name for is a link: its host is written beside it (DECISIONS 173).
    ["site:talks.example", { link: true }],
    ["site:www.sessions.example", { link: true }],
    ["something", { link: true }],
  ])("%s", (key, want) => {
    expect(facetMark(key)).toEqual(want);
  });
});
