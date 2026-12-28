import { describe, expect, it } from "vitest";
import hosts from "../../../testdata/tools/hosts.json";
import { TOOL_NAMES, recognizedTools, toolFor, toolsIn } from "./tools";

// The daemon names tools from the same hosts (internal/outputs, DECISIONS 152).
describe("toolFor and the daemon", () => {
  it.each(hosts.map((h) => [h.url, h.tool]))("%s is %s, as the daemon says", (url, tool) => {
    expect(toolFor(url) ?? "").toBe(tool);
  });
});

describe("toolFor", () => {
  it.each([
    ["https://github.com/example/site/pull/142", "github"],
    ["https://gist.github.com/someone/abc", "github"],
    ["github.com/example", "github"],
    ["https://linear.app/team/issue/ENG-12", "linear"],
    ["https://mail.google.com/mail/u/0/#drafts", "gmail"],
    ["https://calendar.google.com/calendar/r", "googlecalendar"],
    ["https://docs.google.com/document/d/1", "googledocs"],
    ["https://docs.google.com/spreadsheets/d/1", "googlesheets"],
    ["https://drive.google.com/drive/u/0", "googledrive"],
    ["https://www.notion.so/team/Page-1", "notion"],
    ["https://acme.notion.site/Page", "notion"],
    ["https://x.com/someone/status/1", "x"],
    ["https://twitter.com/someone", "x"],
    ["https://acme.slack.com/archives/C1", "slack"],
    ["https://acme.atlassian.net/browse/ENG-1", "jira"],
    ["https://youtu.be/abc", "youtube"],
  ])("maps the host of %s", (url, tool) => {
    expect(toolFor(url)).toBe(tool);
  });

  it("does not match a host that only ends in a tool's name", () => {
    expect(toolFor("https://notgithub.com/x")).toBeUndefined();
    expect(toolFor("https://docs.example.com/brief")).toBeUndefined();
    expect(toolFor("https://acme.atlassian.net/wiki/spaces/ENG")).toBeUndefined();
  });

  it.each([
    ["Slack", "slack"],
    ["github", "github"],
    ["GitHub", "github"],
    ["Google Calendar", "googlecalendar"],
    ["google-docs", "googledocs"],
    ["Twitter", "x"],
    ["X", "x"],
    ["Gmail", "gmail"],
  ])("maps the name %s", (name, tool) => {
    expect(toolFor(name)).toBe(tool);
  });

  it("knows nothing about unknown names and empty strings", () => {
    expect(toolFor("Muninn")).toBeUndefined();
    expect(toolFor("")).toBeUndefined();
    expect(toolFor("   ")).toBeUndefined();
  });

  it("names every tool", () => {
    expect(TOOL_NAMES.github).toBe("GitHub");
    expect(TOOL_NAMES.googlecalendar).toBe("Google Calendar");
  });
});

describe("toolsIn", () => {
  it("finds the services a sentence names, in order, once each", () => {
    expect(toolsIn("Take over its computer to sign in to Slack")).toEqual(["slack"]);
    expect(toolsIn("Read 14 Linear updates and 9 merged PRs on GitHub. Then Slack, then GitHub again.")).toEqual(["linear", "github", "slack"]);
    expect(toolsIn("Connect Google Calendar and Gmail")).toEqual(["googlecalendar", "gmail"]);
  });

  it("does not read common words as services", () => {
    expect(toolsIn("cut it some slack, a linear plan, a vague notion, x marks the spot")).toEqual([]);
  });
});

describe("recognizedTools (DECISIONS 183)", () => {
  it("is every service the link table names, with every host it matches", () => {
    const tools = recognizedTools();
    expect(tools.map((t) => t.id)).toEqual(Object.keys(TOOL_NAMES));
    for (const t of tools) {
      expect(t.hosts.length).toBeGreaterThan(0);
      for (const h of t.hosts) expect(toolFor(`https://${h}/x`)).toBe(t.id);
    }
    expect(tools.find((t) => t.id === "googledocs")?.hosts).toEqual(["docs.google.com/document"]);
  });
});
