import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { ApprovalCardSchema } from "../gen/semper/v1/semper_pb";
import { artifactMeta, artifactWords, askedFor, cardGroups, groupWords, runDuration, runLight, runWhen } from "./runs";
import { MessageRole, RunState, message, run, today, yesterday } from "../test/build";

const now = today(9, 4);

describe("runLight", () => {
  it("maps each run state to its light", () => {
    const at = today(8);
    expect(runLight(run("a", { opened: at, state: RunState.SUCCEEDED }))).toBe("ran");
    expect(runLight(run("a", { opened: at, state: RunState.RUNNING }))).toBe("working");
    expect(runLight(run("a", { opened: at, state: RunState.SENDING }))).toBe("quiet"); // words that wait start nothing (DECISIONS 328)
    expect(runLight(run("a", { opened: at, state: RunState.SETTLED }))).toBe("quiet");
    expect(runLight(run("a", { opened: at, state: RunState.FAILED }))).toBe("failed");
    expect(runLight(run("a", { opened: at, state: RunState.WAITING_HUMAN }))).toBe("needs");
  });
});

describe("runWhen", () => {
  it("names the day for the run list", () => {
    expect(runWhen(today(8, 0), now)).toBe("Today 08:00");
    expect(runWhen(yesterday(8, 1), now)).toBe("Yesterday 08:01");
    expect(runWhen(new Date(2026, 10, 10, 8, 0), now)).toBe("Tue 08:00");
  });
});

describe("runDuration", () => {
  it("says how long a closed run took, and nothing for an open one", () => {
    expect(runDuration(run("a", { opened: today(8, 0), closed: today(8, 7) }))).toBe("7 min");
    expect(runDuration(run("a", { opened: today(8, 0), state: RunState.RUNNING }))).toBe("");
  });
});

describe("askedFor", () => {
  it("is the last ask in a run that waits for you", () => {
    const r = run("standup", { id: "r", opened: today(8), state: RunState.WAITING_HUMAN });
    const messages = [
      message("r", "t1s1", MessageRole.BOT, "Drafted the notes.", today(8, 3)),
      message("r", "t1s2", MessageRole.BOT, "Please sign in.", today(8, 12), {
        approval: create(ApprovalCardSchema, { approvalKind: "computer-handoff", resolvable: false }),
      }),
      message("r", "t1s3", MessageRole.SYSTEM, "Routine edited.", today(8, 13)),
    ];
    expect(askedFor(r, messages)).toBe("t1s2");
  });

  it("is the last bot message when the bot asked in words", () => {
    const r = run("muninn", { id: "r", opened: today(8), state: RunState.WAITING_HUMAN });
    const messages = [
      message("r", "t1u", MessageRole.USER, "Check the issues.", today(8, 0)),
      message("r", "t1s1", MessageRole.BOT, "Found two duplicates.", today(8, 1)),
      message("r", "t1s2", MessageRole.BOT, "Merge them?", today(8, 2)),
    ];
    expect(askedFor(r, messages)).toBe("t1s2");
  });

  it("is nothing when the run does not wait for you", () => {
    const r = run("a", { id: "r", opened: today(8) });
    expect(askedFor(r, [message("r", "t1s1", MessageRole.BOT, "Done.", today(8, 1))])).toBeUndefined();
  });
});


describe("artifactMeta", () => {
  it("says what kind of thing it is and where it lives", () => {
    expect(artifactMeta("github_pr", "https://github.com/example/site/pull/142")).toBe("Pull request on github.com");
    expect(artifactMeta("doc", "https://docs.example.com/brief")).toBe("Doc on docs.example.com");
    expect(artifactMeta("linkedin_post", "https://www.linkedin.com/feed/update/1")).toBe("LinkedIn post on linkedin.com");
  });

  it("says only where it lives when the kind adds nothing", () => {
    expect(artifactMeta("link", "https://example.com/a")).toBe("example.com");
    expect(artifactMeta("other", "https://example.com/a")).toBe("example.com");
  });
});

describe("artifactWords", () => {
  it("is the title and what and where it is", () => {
    expect(artifactWords({ kind: "github_pr", url: "https://github.com/example/site/pull/142", title: "OOMKilled triage" })).toEqual({
      title: "OOMKilled triage",
      meta: "Pull request on github.com",
    });
  });

  it("names a card with no title by its path, never by the host the line under it says", () => {
    expect(artifactWords({ kind: "link", url: "https://github.com/example/site/issues/198", title: "" })).toEqual({
      title: "example/site/issues/198",
      meta: "github.com",
    });
    expect(artifactWords({ kind: "github_pr", url: "https://github.com/example/site/pull/142/", title: " " })).toEqual({
      title: "example/site/pull/142",
      meta: "Pull request on github.com",
    });
  });

  it("says the host once when the link has no path", () => {
    expect(artifactWords({ kind: "link", url: "https://www.example.com/", title: "" })).toEqual({ title: "example.com", meta: "" });
  });
});

describe("cardGroups", () => {
  const card = (url: string, kind = "issue") => ({ kind, url, title: url.split("/").at(-1) ?? "" });
  const gh = (n: number) => card(`https://github.com/example/site/issues/${n}`);

  it("puts cards that share a host together, where the first of them was", () => {
    const linear = card("https://linear.app/example/issue/SEM-41");
    const groups = cardGroups([gh(1), linear, gh(2), gh(3)]);
    expect(groups.map((g) => g.map((c) => c.url))).toEqual([
      [gh(1).url, gh(2).url, gh(3).url],
      [linear.url],
    ]);
  });

  it("tells hosts apart by the host the card shows", () => {
    const doc = card("https://docs.example.com/brief");
    const www = card("https://www.github.com/example/site/issues/9");
    const groups = cardGroups([doc, gh(1), www]);
    expect(groups.map((g) => g.length)).toEqual([1, 2]);
  });
});

describe("groupWords", () => {
  const gh = (n: number, kind = "issue") => ({ kind, url: `https://github.com/example/site/issues/${n}`, title: `#${n}` });

  it("names the tool, then how many of what and where", () => {
    expect(groupWords([gh(1), gh(2), gh(3)])).toEqual({ title: "GitHub", meta: "3 issues on github.com" });
    const mail = (id: string) => ({ kind: "email", url: `https://mail.google.com/mail/u/0/#inbox/${id}`, title: id });
    expect(groupWords([mail("a"), mail("b")])).toEqual({ title: "Gmail", meta: "2 emails on mail.google.com" });
  });

  it("says links when the kinds differ or say nothing, and the host when there is no tool", () => {
    expect(groupWords([gh(1), gh(2, "github_pr")])).toEqual({ title: "GitHub", meta: "2 links on github.com" });
    const site = (p: string) => ({ kind: "other", url: `https://www.example.com/${p}`, title: p });
    expect(groupWords([site("a"), site("b")])).toEqual({ title: "example.com", meta: "2 links" });
  });

  it("names the host when the cards on it are of different tools", () => {
    const doc = { kind: "doc", url: "https://docs.google.com/document/d/1/edit", title: "Plan" };
    const sheet = { kind: "doc", url: "https://docs.google.com/spreadsheets/d/2/edit", title: "Budget" };
    expect(groupWords([doc, sheet])).toEqual({ title: "docs.google.com", meta: "2 docs" });
  });
});
