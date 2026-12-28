// What the app says when the daemon does not start (src/start.ts).
// Run with `pnpm test`: Node's own test runner, no other dependency.
import { test } from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { ASK_EVERY_MS, Patience, Restarts, START_PAGE, closeStart, daemonError, logSince, rebuildSaid, startFailure, startScript, startWords } from "../src/start";

test("reads only what the log got since the daemon started", () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "semper-start-"));
  try {
    const file = path.join(dir, "semper.log");
    fs.writeFileSync(file, "semper: from an earlier start\n");
    const from = fs.statSync(file).size;
    fs.appendFileSync(file, "semper: from this start\n");
    assert.equal(logSince(file, from), "semper: from this start\n");
    assert.equal(daemonError(logSince(file, from)), "from this start");
    assert.equal(logSince(file, fs.statSync(file).size), "", "nothing new");
    assert.equal(logSince(path.join(dir, "missing.log"), 0), "", "no log");
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

test("reads at most the last 64 KiB of a long start", () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "semper-start-"));
  try {
    const file = path.join(dir, "semper.log");
    fs.writeFileSync(file, "x".repeat(100 * 1024) + "\nsemper: the end\n");
    const got = logSince(file, 0);
    assert.equal(got.length, 64 * 1024);
    assert.equal(daemonError(got), "the end");
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

const TOO_NEW =
  "open store /Users/ada/.semper/semper.db: database schema is newer than this semper: it has migration 20, this semper knows up to 17: upgrade semper";

test("takes the error the daemon printed as it stopped", () => {
  assert.equal(daemonError(`semper: ${TOO_NEW}\n`), TOO_NEW);
  assert.equal(daemonError(`semper: ${TOO_NEW}\r\n`), TOO_NEW, "Windows line ends");
});

test("takes the last error, after the daemon's log lines", () => {
  const log = [
    'time=2026-11-17T13:47:35.886+02:00 level=WARN msg="provider call failed" provider=hermes',
    "semper: an older error",
    "Semper is running at http://127.0.0.1:7724. Run semper open in another terminal to sign in.",
    "semper: listen tcp 127.0.0.1:7724: bind: address already in use",
    "",
  ].join("\n");
  assert.equal(daemonError(log), "listen tcp 127.0.0.1:7724: bind: address already in use");
});

test("finds no error when the daemon printed none", () => {
  assert.equal(daemonError(""), null);
  assert.equal(daemonError('time=2026-11-17T13:47:35.886+02:00 level=WARN msg="provider call failed"\n'), null);
  assert.equal(daemonError("Semper is running at http://127.0.0.1:7724.\n"), null, "not an error");
  assert.equal(daemonError("semper: \n"), null, "an empty error");
});

test("a database from a newer Semper says to install the newest one", () => {
  const msg = startFailure({ reason: TOO_NEW, log: "~/.semper/logs/semper.log", daemon: "/Applications/Semper.app/Contents/Resources/bin/semper" });
  assert.match(msg, /^Your Semper data was saved by a newer Semper, and this one cannot open it\. Install the newest Semper, then open it again\./);
  assert.match(msg, /The log is at ~\/\.semper\/logs\/semper\.log\./);
  assert.doesNotMatch(msg, /semper doctor/, "doctor would only say the same");
});

test("another error says what the daemon said, and where its log is", () => {
  const msg = startFailure({
    reason: "open store /Users/ada/.semper/semper.db: file is not a database (26)",
    log: "~/.semper/logs/semper.log",
    daemon: "/Applications/Semper.app/Contents/Resources/bin/semper",
  });
  assert.equal(
    msg,
    "Semper stopped while starting. It said: open store /Users/ada/.semper/semper.db: file is not a database (26)\n\nThe log is at ~/.semper/logs/semper.log.",
  );
});

test("no error names the doctor by the path that exists, not a command that may not", () => {
  const msg = startFailure({ reason: null, log: "~/.semper/logs/semper.log", daemon: "/Applications/Semper.app/Contents/Resources/bin/semper" });
  assert.equal(
    msg,
    "Semper did not answer.\n\nTo see why, run this in a terminal:\n/Applications/Semper.app/Contents/Resources/bin/semper doctor\n\nThe log is at ~/.semper/logs/semper.log.",
  );
});

test("quotes a daemon path with spaces, as on Windows", () => {
  const msg = startFailure({
    reason: null,
    log: "C:\\Users\\Ada Lovelace\\.semper\\logs\\semper.log",
    daemon: "C:\\Users\\Ada Lovelace\\AppData\\Local\\Programs\\Semper\\resources\\bin\\semper.exe",
  });
  assert.match(msg, /\n"C:\\Users\\Ada Lovelace\\AppData\\Local\\Programs\\Semper\\resources\\bin\\semper\.exe" doctor\n/);
});

// The words are the daemon's (rebuildLines, internal/cli/serve_test.go).
const REBUILDING = [
  "Updating your history: 0 of 17425. This happens once after an update.",
  'time=2026-12-26T09:20:01.000+02:00 level=WARN msg="something else"',
  "Updating your history: 1500 of 17425. This happens once after an update.",
  "",
].join("\n");

test("reads how far the daemon is with the history", () => {
  assert.deepEqual(rebuildSaid(REBUILDING), { done: 1500, of: 17425 });
  assert.deepEqual(rebuildSaid(REBUILDING.replaceAll("\n", "\r\n")), { done: 1500, of: 17425 }, "Windows line ends");
  assert.equal(rebuildSaid(""), null);
  assert.equal(rebuildSaid("Semper is running at http://127.0.0.1:7724."), null);
});

test("says why the app waits, and how far it is", () => {
  assert.deepEqual(startWords(null), { title: "Starting Semper", note: "", part: null });
  assert.deepEqual(startWords({ done: 0, of: 0 }), { title: "Starting Semper", note: "", part: null }, "nothing to go through");
  const w = startWords({ done: 1500, of: 17425 });
  assert.equal(w.title, "Updating your history");
  assert.equal(w.note, "1,500 of 17,425. This happens once after an update. If you quit now, it starts over next time.");
  assert.ok(w.part !== null && w.part > 0.08 && w.part < 0.09);
});

test("waits as long as the daemon gets further", () => {
  const p = new Patience();
  assert.equal(p.shouldSay, false, "a usual start shows no small window");
  // 20 minutes of a rebuild that moves every minute.
  for (let i = 0; i < 20 * 60 * 4; i++) {
    p.waited(ASK_EVERY_MS, { done: Math.floor(i / 240) * 500, of: 10_000 });
    assert.equal(p.isOver, false, `gave up after ${i} waits`);
  }
  assert.equal(p.shouldSay, true);
});

test("gives up on a daemon that runs but neither answers nor gets further", () => {
  for (const said of [null, { done: 500, of: 10_000 }]) {
    const p = new Patience();
    let waits = 0;
    while (!p.isOver && waits < 10_000) {
      p.waited(ASK_EVERY_MS, said);
      waits++;
    }
    const seconds = (waits * ASK_EVERY_MS) / 1000;
    assert.ok(seconds >= 60 && seconds <= 120, `gave up after ${seconds} s`);
  }
});

test("the small window loads nothing, and its words cannot become code", () => {
  assert.doesNotMatch(START_PAGE, /https?:|<script|src=/);
  assert.match(START_PAGE, /default-src 'none'/);
  assert.match(START_PAGE, /<body><svg [^>]*aria-hidden="true"[^>]*><path /, "Semper's mark comes first");
  const script = startScript({ title: '"); alert(1); ("', note: "</script>", part: 0.5 });
  assert.ok(script.includes(JSON.stringify('"); alert(1); ("')));
  assert.ok(script.includes('"50%"'));
  assert.doesNotThrow(() => new Function(script));
});

test("starts a stopped daemon again, later each time, and then asks", () => {
  const r = new Restarts();
  const waits: (number | null)[] = [];
  for (let i = 0; i < 6; i++) waits.push(r.next(i * 1000));
  assert.deepEqual(waits, [500, 2000, 5000, 15000, 30000, null]);
  assert.equal(r.next(20 * 60_000), 500, "a stop long after counts from the start");
  const again = new Restarts();
  for (let i = 0; i < 5; i++) again.next(0);
  again.clear();
  assert.equal(again.next(1), 500, "the person said to try again");
});

test("a taken port says another program has it, not a command to run", () => {
  const msg = startFailure({
    reason: "listen on 127.0.0.1:7724: listen tcp 127.0.0.1:7724: bind: address already in use (is Semper already running? try --port)",
    log: "~/.semper/logs/semper.log",
    daemon: "/Applications/Semper.app/Contents/Resources/bin/semper",
  });
  assert.match(msg, /^Another program on this computer uses the port Semper needs\. Quit it, then open Semper again\./);
  assert.match(msg, /The log is at ~\/\.semper\/logs\/semper\.log\.$/);
});

test("another user on Semper's port is said plainly, first", () => {
  const msg = startFailure({
    reason:
      "listen on 127.0.0.1:7724: listen tcp4 127.0.0.1:7724: bind: address already in use. Another user of this computer (sam) has this port, so a page at http://127.0.0.1:7724 is not Semper's: close it and type nothing there.",
    log: "~/.semper/logs/semper.log",
    daemon: "semper",
  });
  assert.match(msg, /^Another user of this computer has the port Semper needs, so Semper did not start\. A page at Semper's address is not Semper's now: type nothing there\./);
  assert.match(msg, /Ask them to quit that program, or restart the computer/);
});

test("takes the bar off the Dock icon before the small window goes", () => {
  // macOS draws the bar on the app's icon, not on the window: closing the window leaves it there.
  const did: string[] = [];
  let gone = false;
  const w = { isDestroyed: () => gone, setProgressBar: (part: number) => void did.push(`bar ${part}`), destroy: () => void (did.push("gone"), (gone = true)) };
  closeStart(w);
  assert.deepEqual(did, ["bar -1", "gone"]);
  closeStart(w);
  closeStart(null);
  assert.deepEqual(did, ["bar -1", "gone"], "nothing to do twice");
});
