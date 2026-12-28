// Opening Semper at login (src/login.ts, DECISIONS 327).
import { test } from "node:test";
import assert from "node:assert/strict";
import { AT_LOGIN, loginState, offersLogin, openedAtLogin } from "../src/login";

test("offers it only in the installed app, where the system has a list of login items", () => {
  assert.equal(offersLogin("darwin", true), true);
  assert.equal(offersLogin("win32", true), true);
  assert.equal(offersLogin("linux", true), false);
  assert.equal(offersLogin("darwin", false), false, "a development build would register Electron itself");
});

test("reads what macOS says", () => {
  assert.deepEqual(loginState({ openAtLogin: true, status: "enabled" }), { on: true });
  assert.deepEqual(loginState({ openAtLogin: false, status: "not-registered" }), { on: false });
  assert.deepEqual(loginState({ openAtLogin: false, status: "not-found" }), { on: false });
  // Asked for, and macOS waits for the person: on, with what is left to do.
  assert.deepEqual(loginState({ openAtLogin: false, status: "requires-approval" }), { on: true, note: "needs_ok" });
});

test("reads a system that gives no status", () => {
  assert.deepEqual(loginState({ openAtLogin: true }), { on: true });
  assert.deepEqual(loginState({ openAtLogin: false }), { on: false });
});

test("says so when the system did not take the change", () => {
  assert.deepEqual(loginState({ openAtLogin: false, status: "not-registered" }, { asked: true }), { on: false, note: "refused" });
  assert.deepEqual(loginState({ openAtLogin: true, status: "enabled" }, { asked: false }), { on: true, note: "refused" });
  assert.deepEqual(loginState({ openAtLogin: true, status: "enabled" }, { asked: true }), { on: true });
  assert.deepEqual(loginState({ openAtLogin: false, status: "requires-approval" }, { asked: true }), { on: true, note: "needs_ok" });
});

test("an app outside Applications is moved first: macOS would open a copy that is gone", () => {
  assert.deepEqual(loginState({ openAtLogin: false, status: "not-registered" }, { movable: true }), { on: false, note: "move_first" });
  assert.deepEqual(loginState({ openAtLogin: true, status: "enabled" }, { movable: true }), { on: true });
});

test("knows it was the login that opened it", () => {
  assert.equal(openedAtLogin({ wasOpenedAtLogin: true }, []), true);
  assert.equal(openedAtLogin({ wasOpenedAtLogin: false }, ["/x/Semper"]), false);
  assert.equal(openedAtLogin({}, ["C:\\Semper.exe", AT_LOGIN]), true);
});
