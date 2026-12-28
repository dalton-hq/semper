import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { BotSchema } from "../gen/semper/v1/semper_pb";
import {
  agentJson,
  agentLines,
  agentMessage,
  asOneCommand,
  connectLine,
  firstWord,
  insideLines,
  listenLine,
  onlyReports,
  ownConnection,
  ownName,
  runLine,
  semperCommand,
  type OwnCommand,
} from "./ownBots";

const mac: OwnCommand = { command: "/Users/ana/.semper/bin/semper", home: "", windows: false, userHome: "/Users/ana" };
const lab: OwnCommand = { command: "/tmp/my lab/bin/semper", home: "/tmp/my lab", windows: false, userHome: "/Users/ana" };
const win: OwnCommand = { command: "C:\\Program Files\\Semper\\semper.exe", home: "", windows: true, userHome: "C:\\Users\\ana" };

describe("the line to copy", () => {
  it("is short in the usual home, and whole anywhere else", () => {
    expect(semperCommand(mac)).toBe("~/.semper/bin/semper");
    expect(semperCommand(lab)).toBe("SEMPER_HOME='/tmp/my lab' '/tmp/my lab/bin/semper'");
    expect(semperCommand(win)).toBe('"C:\\Program Files\\Semper\\semper.exe"');
  });

  it("puts the bot's name and the command the person typed in it", () => {
    expect(runLine(mac, "Nightly Backup", "./backup.sh --all")).toBe("~/.semper/bin/semper bot run nightly-backup -- ./backup.sh --all");
    expect(runLine(mac, "", "")).toBe("~/.semper/bin/semper bot run backup -- ./backup.sh");
    expect(listenLine(mac, "claude", "claude -p")).toBe("~/.semper/bin/semper bot listen claude --remember -- claude -p");
  });

  it("keeps more than one command together", () => {
    // Without a shell of its own, the terminal would hand only the first half to semper.
    expect(asOneCommand("pg_dump app | gzip > app.gz", false)).toBe("sh -c 'pg_dump app | gzip > app.gz'");
    expect(asOneCommand("cd it's && ./go", false)).toBe(`sh -c 'cd it'\\''s && ./go'`);
    expect(asOneCommand("DEBUG=1 ./go", false)).toBe("sh -c 'DEBUG=1 ./go'");
    expect(asOneCommand("./go --name=x", false)).toBe("./go --name=x");
    expect(asOneCommand("copy a b & del a", true)).toBe('cmd /c "copy a b & del a"');
  });

  it("makes a name out of what is typed", () => {
    expect(ownName("My Blog!", "x")).toBe("my-blog");
    expect(ownName("  ", "helper")).toBe("helper");
    expect(ownName("a".repeat(60), "x")).toHaveLength(48);
  });

  it("asks and reports from inside a script without a name", () => {
    expect(insideLines(mac).ask).toBe('answer=$(~/.semper/bin/semper bot ask "Delete the old copies?" --option Yes --option No)');
    expect(insideLines(lab).report).not.toContain("SEMPER_HOME"); // semper bot run hands it on
  });
});

describe("an agent", () => {
  it("is one command for all of them here (DECISIONS 386)", () => {
    expect(connectLine(mac)).toBe("~/.semper/bin/semper connect");
    expect(connectLine(lab)).toBe("SEMPER_HOME='/tmp/my lab' '/tmp/my lab/bin/semper' connect");
  });

  it("is one command for Claude Code and for Codex", () => {
    expect(agentLines(mac).map((a) => a.line)).toEqual([
      "claude mcp add -s user semper -- ~/.semper/bin/semper bot mcp",
      "codex mcp add semper -- ~/.semper/bin/semper bot mcp",
    ]);
    expect(agentLines(lab).map((a) => a.line)).toEqual([
      "claude mcp add -s user semper -e SEMPER_HOME='/tmp/my lab' -- '/tmp/my lab/bin/semper' bot mcp",
      "codex mcp add --env SEMPER_HOME='/tmp/my lab' semper -- '/tmp/my lab/bin/semper' bot mcp",
    ]);
  });

  it("gets the full path where no shell reads it", () => {
    expect(JSON.parse(agentJson(mac))).toEqual({ mcpServers: { semper: { command: "/Users/ana/.semper/bin/semper", args: ["bot", "mcp"] } } });
    expect(JSON.parse(agentJson(lab)).mcpServers.semper.env).toEqual({ SEMPER_HOME: "/tmp/my lab" });
    expect(agentMessage(mac)).toContain("/Users/ana/.semper/bin/semper bot mcp");
    expect(agentMessage(lab)).toContain("SEMPER_HOME=/tmp/my lab");
  });
});

describe("a script", () => {
  it("only reports: no message would ever reach it", () => {
    const script = { provider: "local", route: "pickup" };
    expect(onlyReports(script, [{ writable: false }])).toBe(true);
    expect(onlyReports(script, [{ writable: false }, { writable: true }])).toBe(false); // it read words once
    expect(onlyReports(script, [])).toBe(false);
    expect(onlyReports({ ...script, route: "listening" }, [{ writable: false }])).toBe(false);
    expect(onlyReports({ provider: "hermes", route: "" }, [{ writable: false }])).toBe(false);
  });
});

describe("its first word", () => {
  const since = new Date(2026, 11, 27, 16, 0);
  const bot = (name: string, minutes: number, more = {}) =>
    create(BotSchema, { botKey: `local:${name}`, name, provider: "local", lastActivityAt: timestampFromDate(new Date(since.getTime() + minutes * 60_000)), ...more });

  it("is a new bot's, or one that was here and spoke again", () => {
    const known = new Set(["local:old"]);
    expect(firstWord([bot("old", -5)], known, since)).toBeUndefined();
    expect(firstWord([bot("old", 2)], known, since)?.name).toBe("old");
    expect(firstWord([bot("old", 2), bot("blog", 1)], known, since)?.name).toBe("blog");
    expect(firstWord([bot("x", 1, { provider: "claude-duet" })], known, since)).toBeUndefined();
  });

  it("shows in the row, with who listens now", () => {
    expect(ownConnection(undefined, []).state).toBe("Ready");
    expect(ownConnection(undefined, [bot("blog", 0)]).line).toBe("blog reports to Semper.");
    expect(ownConnection(undefined, [bot("blog", 0, { route: "listening" })]).line).toBe("blog reports to Semper. It listens now.");
    expect(ownConnection(undefined, [bot("a", 0), bot("b", 0, { route: "listening" })]).line).toBe("2 bots report to Semper. 1 listens now.");
  });
});
