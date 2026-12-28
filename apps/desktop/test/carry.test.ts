// What the desktop app carries over from before a rename (src/carry.ts,
// DECISIONS 070). Run with `pnpm test`: Node's own test runner.
import { test } from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { APP_NAME, ENV_PREFIX, FORMER_APP_NAMES, FORMER_ENV_PREFIXES, adoptFormerEnv, carryUserData, formerFolders } from "../src/carry";

function tmp(): string {
  return fs.mkdtempSync(path.join(os.tmpdir(), "carry-"));
}

test("reads a variable under a former prefix when the current one is not set", () => {
  const env: NodeJS.ProcessEnv = { OLD_HOME: "/data/x", OLD_PORT: "7000", NEW_PORT: "7724", OLDER_BIN: "/b", PATH: "/bin" };
  const adopted = adoptFormerEnv(env, "NEW_", ["OLD_"]);
  assert.deepEqual(adopted, [{ old: "OLD_HOME", new: "NEW_HOME" }]);
  assert.equal(env.NEW_HOME, "/data/x");
  assert.equal(env.NEW_PORT, "7724", "the current name wins");
  assert.equal(env.NEW_BIN, undefined, "OLDER_ is not a former prefix");
});

test("an empty current variable still wins, and nothing is set when neither is", () => {
  const env: NodeJS.ProcessEnv = { OLD_ALLOW_SEND: "1", NEW_ALLOW_SEND: "" };
  assert.deepEqual(adoptFormerEnv(env, "NEW_", ["OLD_"]), []);
  assert.equal(env.NEW_ALLOW_SEND, "");
  const none: NodeJS.ProcessEnv = {};
  adoptFormerEnv(none, "NEW_", ["OLD_"]);
  assert.deepEqual(none, {});
});

test("a former prefix equal to the current one is skipped", () => {
  const env: NodeJS.ProcessEnv = { NEW_HOME: "/x" };
  assert.deepEqual(adoptFormerEnv(env, "NEW_", ["NEW_"]), []);
});

test("names the data folders the app had under a former name", () => {
  const appData = "/Users/me/Library/Application Support";
  assert.deepEqual(formerFolders(path.join(appData, "New"), "New", ["Old", "Older"]), [path.join(appData, "Old"), path.join(appData, "Older")]);
  // A development run keeps its data under the package name.
  assert.deepEqual(formerFolders(path.join(appData, "new-desktop"), "New", ["Old"]), [path.join(appData, "old-desktop")]);
  assert.deepEqual(formerFolders(path.join(appData, "New"), "New", ["New"]), []);
  assert.deepEqual(formerFolders(path.join(appData, "Other"), "New", ["Old"]), []);
});

test("copies the newest former data folder once, leaving its lock behind", () => {
  const dir = tmp();
  const old = path.join(dir, "Old");
  fs.mkdirSync(path.join(old, "Local Storage", "leveldb"), { recursive: true });
  fs.writeFileSync(path.join(old, "Local Storage", "leveldb", "000003.log"), "semper.theme=dark");
  fs.symlinkSync("host-123", path.join(old, "SingletonLock"));
  fs.mkdirSync(path.join(dir, "Older"));
  const current = path.join(dir, "New");

  assert.equal(carryUserData(current, [old, path.join(dir, "Older")]), old);
  assert.equal(fs.readFileSync(path.join(current, "Local Storage", "leveldb", "000003.log"), "utf8"), "semper.theme=dark");
  assert.equal(fs.existsSync(path.join(current, "SingletonLock")), false, "the old app's lock is not copied");
  assert.equal(fs.existsSync(path.join(old, "Local Storage")), true, "the former folder stays");
  assert.equal(carryUserData(current, [old]), undefined, "the second start copies nothing");
});

test("copies nothing when the current folder exists or no former one does", () => {
  const dir = tmp();
  fs.mkdirSync(path.join(dir, "Old"));
  fs.mkdirSync(path.join(dir, "New"));
  assert.equal(carryUserData(path.join(dir, "New"), [path.join(dir, "Old")]), undefined);
  assert.equal(carryUserData(path.join(dir, "Fresh"), [path.join(dir, "Missing")]), undefined);
  assert.equal(fs.existsSync(path.join(dir, "Fresh")), false);
});

test("knows the names from before the rename", () => {
  assert.ok(FORMER_APP_NAMES.includes("Orus")); // rename:keep
  assert.ok(FORMER_ENV_PREFIXES.includes("ORUS_")); // rename:keep
  assert.equal(ENV_PREFIX, APP_NAME.toUpperCase() + "_");
});

test("the app and its helpers share one bundle id, named after the app", () => {
  // scripts/package-mac.sh sets them; a half-done rename would split them.
  const script = fs.readFileSync(path.join(__dirname, "..", "..", "scripts", "package-mac.sh"), "utf8");
  const product = /"productName": "([^"]+)"/.exec(script)?.[1];
  assert.equal(product, APP_NAME);
  const ids = [...script.matchAll(/CFBundleIdentifier -string "([^"]+)"/g)].map((m) => m[1]);
  assert.ok(ids.length >= 2, "the app and its helpers");
  const appId = `ai.daltonhq.${APP_NAME.toLowerCase()}`;
  for (const id of ids) assert.ok(id === appId || id.startsWith(`${appId}.helper`), id);
  assert.ok(ids.includes(appId));
});
