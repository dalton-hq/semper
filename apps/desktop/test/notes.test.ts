// The notes the page hands the main process (src/notes.ts). Run with
// `pnpm test`: Node's own test runner, no other dependency.
import { test } from "node:test";
import assert from "node:assert/strict";
import { noteResult, parseNote, safePath } from "../src/notes";

test("takes a note with a title, a body and a page in Semper", () => {
  assert.deepEqual(parseNote({ group: "grokbot:social", title: "social", body: "Publish the post?", path: "/run/run_abc" }), {
    group: "grokbot:social",
    title: "social",
    body: "Publish the post?",
    path: "/run/run_abc",
  });
});

test("refuses anything that is not a note", () => {
  for (const bad of [null, "hi", 42, [], {}, { title: 1, body: "x", path: "/" }, { title: "x", body: "x" }, { title: "", body: "x", path: "/" }]) {
    assert.equal(parseNote(bad), undefined, JSON.stringify(bad));
  }
});

test("opens only the Inbox, a thread or a run, never another site or a scheme", () => {
  for (const ok of ["/", "/agent/grokbot:demo-social", "/agent/grokbot%3Asocial", "/run/run_abc"]) assert.equal(safePath(ok), ok);
  for (const bad of ["https://evil.example", "//evil.example", "javascript:alert(1)", "/settings/../..", "/agent/a/b", "/run/", "/agent/a b", "/run/x?y=1", ""]) {
    assert.equal(safePath(bad), "/", bad);
  }
});

test("cuts long text and drops control characters", () => {
  const n = parseNote({ group: "g", title: "t\u0007itle", body: "x".repeat(2000), path: "/" });
  assert.ok(n);
  assert.equal(n.title, "title");
  assert.equal(n.body.length, 300);
  assert.ok(n.body.endsWith("…"));
});

test("says what the system did with a note, in plain text", () => {
  assert.deepEqual(noteResult("semper-test", { shown: true }), { group: "semper-test", shown: true });
  assert.deepEqual(noteResult("semper-test", { error: "Notifications are not allowed\nfor this application" }), {
    group: "semper-test",
    shown: false,
    error: "Notifications are not allowedfor this application",
  });
  assert.deepEqual(noteResult("g", { error: new Error("UNErrorDomain error 1") }), { group: "g", shown: false, error: "UNErrorDomain error 1" });
  assert.deepEqual(noteResult("g", { error: undefined }), { group: "g", shown: false, error: "no reason given" });
  assert.equal(noteResult("g", { error: "x".repeat(500) }).error?.length, 300);
});
