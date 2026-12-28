// What differs between macOS, Windows and Linux in the shell (src/platform.ts).
// Run with `pnpm test`: Node's own test runner, no other dependency.
import { test } from "node:test";
import assert from "node:assert/strict";
import { TRAY_STOP_ALL, daemonFile, frameMayNavigate, isKeptFile, mayOpenOutside, printedLink, signInRoute, trayIcon, wentOn } from "../src/platform";

const ORIGIN = "http://127.0.0.1:7724";

test("the daemon is semper.exe on Windows and semper elsewhere", () => {
  assert.equal(daemonFile("win32"), "semper.exe");
  assert.equal(daemonFile("darwin"), "semper");
  assert.equal(daemonFile("linux"), "semper");
});

test("Windows signs in through the CLI, because Node cannot reach a Unix socket there", () => {
  assert.equal(signInRoute("win32"), "cli");
  assert.equal(signInRoute("darwin"), "socket");
  assert.equal(signInRoute("linux"), "socket");
});

test("takes the link semper open --print wrote, and nothing else", () => {
  const link = `${ORIGIN}/auth?code=abc123`;
  assert.equal(printedLink(`${link}\n`, ORIGIN), link);
  assert.equal(printedLink(`${link}\r\n`, ORIGIN), link);
  assert.equal(printedLink("", ORIGIN), null);
  assert.equal(printedLink("Semper is not running. Start it with semper serve.\n", ORIGIN), null);
  assert.equal(printedLink(`http://127.0.0.1:9999/auth?code=abc\n`, ORIGIN), null, "another port");
  assert.equal(printedLink(`https://example.com/?u=${link}\n`, ORIGIN), null, "another site");
  assert.equal(printedLink(`${ORIGIN}/settings\n`, ORIGIN), null, "not a sign-in link");
  assert.equal(printedLink(`${link}\n${link}\n`, ORIGIN), null, "two lines");
});

test("the tray uses the template image on macOS and the colored S elsewhere", () => {
  assert.equal(trayIcon("darwin"), "trayTemplate.png");
  assert.equal(trayIcon("win32"), "tray.png");
  assert.equal(trayIcon("linux"), "tray.png");
});

test("a frame inside the window goes nowhere", () => {
  assert.equal(frameMayNavigate("about:blank"), true);
  assert.equal(frameMayNavigate("about:srcdoc"), true);
  for (const url of ["https://evil.example/", `${ORIGIN}/`, `${ORIGIN}/settings`, "javascript:alert(1)", "file:///etc/passwd", "nonsense"]) {
    assert.equal(frameMayNavigate(url), false, url);
  }
});

test("a file Semper keeps opens in the app, which is signed in; nothing else of the daemon does", () => {
  assert.equal(isKeptFile(`${ORIGIN}/attachments/${"a".repeat(64)}?name=shot.png&pass=x`, ORIGIN), true);
  for (const url of [`${ORIGIN}/`, `${ORIGIN}/licenses.txt`, `${ORIGIN}/attachments/../auth?code=x`, `${ORIGIN}/auth?code=x`, "http://127.0.0.1:9999/attachments/a", "https://example.com/attachments/a", "nonsense"]) {
    assert.equal(isKeptFile(url, ORIGIN), false, url);
  }
});

test("opens outside only the web, mail, a phone, a maps search and Grok Bot's app (DECISIONS 197)", () => {
  for (const url of [
    "https://talks.example.com/talks",
    "http://example.com/",
    "mailto:dana@talks.example.com",
    "mailto:dana@talks.example.com?subject=Hi",
    "tel:+14155550132",
    "tel:4155550132",
    "maps://?q=1%20Infinite%20Loop%2C%20Cupertino%2C%20CA%2095014",
    "grokbot://agent/abc",
  ]) {
    assert.equal(mayOpenOutside(url), true, url);
  }
  for (const url of [
    "javascript:alert(1)",
    "file:///etc/passwd",
    "data:text/html,<script>alert(1)</script>",
    "vbscript:msgbox",
    "smb://server/share",
    "ms-msdt:/id",
    "x-apple.systempreferences:com.apple.preference",
    "tel:+1;phone-context=evil",
    "tel:*21*123#",
    "tel:",
    "mailto:",
    "maps://evil.example.com/",
    "maps:?q=x",
    "not a url",
    "",
  ]) {
    assert.equal(mayOpenOutside(url), false, url);
  }
});

test("Stop all in the menu bar opens the review, never a stop by itself (DECISIONS 204)", () => {
  assert.equal(TRAY_STOP_ALL.path, "/stop");
  assert.ok(TRAY_STOP_ALL.label.endsWith("…"), "it opens a window first");
});

test("the sign-in page going on to the app is not a failed load", () => {
  const aborted = Object.assign(new Error("ERR_ABORTED (-3) loading 'http://127.0.0.1:7724/auth'"), { code: "ERR_ABORTED", errno: -3 });
  const refused = Object.assign(new Error("ERR_CONNECTION_REFUSED (-102) loading 'http://127.0.0.1:7724/auth'"), { code: "ERR_CONNECTION_REFUSED", errno: -102 });
  assert.equal(wentOn(aborted), true);
  assert.equal(wentOn(refused), false);
  assert.equal(wentOn(new Error("the window is gone")), false);
  assert.equal(wentOn(undefined), false);
});
