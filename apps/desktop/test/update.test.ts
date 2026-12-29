// Updating the app from inside it (src/update.ts, DECISIONS 406).
import { test } from "node:test";
import assert from "node:assert/strict";
import { RETRY_AFTER_MS, Updates, cleanHeaders, mayFetch, newer, offersUpdates, plainReason, trialHost, type Engine, type UpdateState } from "../src/update";

const mac = { platform: "darwin", packaged: true, version: "0.1.1", feed: true };

test("only a release updates itself: never a build of ours, whose number is lower than every release", () => {
  assert.equal(offersUpdates(mac), true);
  for (const version of ["0.0.0-239-gabc1234", "0.1.0-3-gabc1234", "0.1.1-dirty", "0.2.0-rc.1", "0.1.0-dev", "0.0.0", "dev", ""]) {
    assert.equal(offersUpdates({ ...mac, version }), false, version);
  }
  assert.equal(offersUpdates({ ...mac, packaged: false }), false, "a development run");
  assert.equal(offersUpdates({ ...mac, feed: false }), false, "a package that does not say where its releases are");
});

test("Homebrew updates what it installed", () => {
  assert.equal(offersUpdates({ ...mac, homebrew: true }), false);
});

test("on Linux an AppImage and a .deb update themselves, and nothing else does", () => {
  const linux = { ...mac, platform: "linux" };
  assert.equal(offersUpdates(linux), false);
  assert.equal(offersUpdates({ ...linux, appImage: "/home/a/Semper.AppImage" }), true);
  assert.equal(offersUpdates({ ...linux, packageType: "deb" }), true);
  assert.equal(offersUpdates({ ...linux, packageType: "rpm" }), false);
  assert.equal(offersUpdates({ ...mac, platform: "win32" }), true);
});

test("compares versions as numbers", () => {
  assert.equal(newer("0.1.10", "0.1.9"), true);
  assert.equal(newer("0.1.1", "0.1.1"), false);
  assert.equal(newer("0.1.0", "0.1.1"), false);
  assert.equal(newer("1.0.0", "0.9.9"), true);
  assert.equal(newer("0.2.0-rc.1", "0.1.0"), false, "a pre-release is never offered");
  assert.equal(newer("junk", "0.1.0"), false);
});

test("the updater reaches Semper's releases and GitHub's file hosts, and nothing else", () => {
  for (const ok of [
    "https://github.com/dalton-hq/semper/releases.atom",
    "https://github.com/dalton-hq/semper/releases/latest",
    "https://github.com/dalton-hq/semper/releases/download/v0.1.1/latest-mac.yml",
    "https://release-assets.githubusercontent.com/github-production-release-asset/1?sig=x",
    "https://objects.githubusercontent.com/x",
  ]) assert.equal(mayFetch(ok), true, ok);
  for (const no of [
    "http://github.com/dalton-hq/semper/releases/latest",
    "https://github.com/someone/semper/releases/latest",
    "https://github.com/dalton-hq/semper-other/releases/latest",
    "https://github.com/dalton-hq/semper/releases/../../../someone/x/releases/latest",
    "https://github.com:8443/dalton-hq/semper/releases/latest",
    "https://a:b@github.com/dalton-hq/semper/releases/latest",
    "https://githubusercontent.com.evil.example/x",
    "https://evilgithubusercontent.com/x",
    "http://127.0.0.1:7749/dalton-hq/semper/releases.atom",
    "file:///etc/passwd",
    "junk",
  ]) assert.equal(mayFetch(no), false, no);
});

test("a build made for a trial reaches the stand-in for GitHub it names, on this computer only", () => {
  assert.equal(trialHost("provider: github\nhost: 127.0.0.1:7749\nprotocol: http\n"), "127.0.0.1:7749");
  assert.equal(trialHost("provider: github\nowner: dalton-hq\n"), null);
  assert.equal(trialHost("host: evil.example:443\n"), null);
  assert.equal(mayFetch("http://127.0.0.1:7749/dalton-hq/semper/releases.atom", "127.0.0.1:7749"), true);
  assert.equal(mayFetch("http://127.0.0.1:7750/x", "127.0.0.1:7749"), false);
});

test("no request carries the id the updater makes up for this computer", () => {
  const got = cleanHeaders({ "x-user-staging-id": "8f1c", "X-User-Staging-Id": "8f1c", "User-Agent": "Mozilla/5.0 (Macintosh)", accept: "*/*", Cookie: "a=b", "Accept-Language": "he-IL", Range: "bytes=0-9" }, "0.1.1");
  assert.deepEqual(got, { "User-Agent": "semper/0.1.1", accept: "*/*", Range: "bytes=0-9" });
});

test("says in plain words why it did not work", () => {
  const says = (m: string, code?: string) => plainReason(Object.assign(new Error(m), code ? { code } : {}));
  assert.match(says("net::ERR_INTERNET_DISCONNECTED"), /could not reach GitHub/);
  assert.match(says("net::ERR_NAME_NOT_RESOLVED"), /could not reach GitHub/);
  assert.match(says("sha512 checksum mismatch, expected x", "ERR_CHECKSUM_MISMATCH"), /not the file Semper released/);
  assert.match(says("Cannot find latest-mac.yml in the latest release artifacts", "ERR_UPDATER_CHANNEL_FILE_NOT_FOUND"), /no update for this app/);
  assert.match(says("Code signature at URL file:///x did not pass validation: code failed to satisfy specified code requirement(s)"), /not signed by Dalton AI/);
  assert.match(says("Cannot update while running on a read-only volume. The application is on a read-only volume."), /Applications folder/);
  assert.match(says("ENOSPC: no space left on device, write"), /disk is full/);
  const other = says("Something odd\n    at foo (/Users/someone/secret.js:1)");
  assert.equal(other, "The updater said: Something odd.");
  assert.ok(says("x".repeat(5000)).length < 260);
});

/** An engine the test steers. */
function fake(o: { newest?: string | null; download?: () => Promise<void>; install?: () => Promise<void> } = {}) {
  const calls: string[] = [];
  let part: (p: number) => void = () => {};
  const engine: Engine = {
    newest: async () => (calls.push("newest"), o.newest === undefined ? "0.1.1" : o.newest),
    download: async (onPart) => {
      calls.push("download");
      part = onPart;
      await o.download?.();
    },
    install: async () => {
      calls.push("install");
      await o.install?.();
    },
  };
  return { engine, calls, part: (p: number) => part(p) };
}

function follow(engine: Engine, now = () => 0) {
  const said: UpdateState[] = [];
  let made = 0;
  const u = new Updates({ engine: async () => (made++, engine), running: "0.1.0", say: (s) => said.push(s), now });
  return { u, said, made: () => made };
}

test("a newer version is downloaded, then waits for the click", async () => {
  const f = fake();
  const { u, said } = follow(f.engine);
  assert.deepEqual(u.state, { step: "idle" });
  await u.look("0.1.1");
  assert.deepEqual(said, [
    { step: "downloading", version: "0.1.1", part: null },
    { step: "ready", version: "0.1.1" },
  ]);
  assert.deepEqual(f.calls, ["newest", "download"], "nothing installs without a click");
  await u.look("0.1.1");
  assert.deepEqual(f.calls, ["newest", "download"], "it is here already");
  await u.restart();
  assert.deepEqual(f.calls, ["newest", "download", "install"]);
  assert.deepEqual(said.at(-1), { step: "restarting", version: "0.1.1" });
});

test("the updater is not even loaded until something newer is out", async () => {
  const f = fake();
  const { u, made } = follow(f.engine);
  await u.look("0.1.0");
  await u.look("junk");
  await u.look(undefined);
  await u.restart();
  await u.retry();
  assert.equal(made(), 0);
});

test("says how far the download is, in whole percents", async () => {
  let done!: () => void;
  const f = fake({ download: () => new Promise<void>((r) => (done = r)) });
  const { u, said } = follow(f.engine);
  const looking = u.look("0.1.1");
  await new Promise((r) => setImmediate(r));
  for (const p of [0.101, 0.102, 0.109, 0.42, 1.7, Number.NaN]) f.part(p);
  await u.look("0.1.1"); // busy: not a second download
  await u.restart(); // nothing to restart into yet
  done();
  await looking;
  assert.deepEqual(said.filter((s) => s.step === "downloading").map((s) => (s as { part: number | null }).part), [null, 0.1, 0.42, 1]);
  assert.deepEqual(f.calls, ["newest", "download"]);
});

test("a still newer version replaces the one that waits", async () => {
  const f = fake();
  const { u } = follow(f.engine);
  await u.look("0.1.1");
  f.engine.newest = async () => "0.1.2";
  await u.look("0.1.2");
  assert.deepEqual(u.state, { step: "ready", version: "0.1.2" });
});

test("a failed download says why, tries again within the hour only when asked", async () => {
  let fail = true;
  let clock = 0;
  const f = fake({ download: async () => { if (fail) throw new Error("net::ERR_INTERNET_DISCONNECTED"); } });
  const { u } = follow(f.engine, () => clock);
  await u.look("0.1.1");
  assert.equal(u.state.step, "failed");
  assert.equal((u.state as { version: string }).version, "0.1.1");
  clock = RETRY_AFTER_MS - 1;
  await u.look("0.1.1");
  assert.equal(f.calls.length, 2, "not again so soon");
  fail = false;
  await u.retry();
  assert.deepEqual(u.state, { step: "ready", version: "0.1.1" });
});

test("a failed download is tried again by itself after an hour", async () => {
  let clock = 0;
  let fail = true;
  const f = fake({ download: async () => { if (fail) throw new Error("x"); } });
  const { u } = follow(f.engine, () => clock);
  await u.look("0.1.1");
  clock = RETRY_AFTER_MS;
  fail = false;
  await u.look("0.1.1");
  assert.equal(u.state.step, "ready");
});

test("a release whose files are not up yet is not an update", async () => {
  for (const newest of [null, "0.1.0", "0.2.0-rc.1"]) {
    const f = fake({ newest });
    const { u } = follow(f.engine);
    await u.look("0.1.1");
    assert.equal(u.state.step, "failed");
    assert.deepEqual(f.calls, ["newest"]);
  }
});

test("an install that fails says why, and the old Semper goes on", async () => {
  const f = fake({ install: async () => { throw new Error("Code signature at URL file:///x did not pass validation"); } });
  const { u } = follow(f.engine);
  await u.look("0.1.1");
  await u.restart();
  assert.equal(u.state.step, "failed");
  assert.match((u.state as { reason: string }).reason, /not signed by Dalton AI/);
});

test("this app is the newest already, and an older Semper answers it", async () => {
  const { u, made } = follow(fake().engine);
  await u.look("0.1.0");
  assert.deepEqual(u.state, { step: "current", version: "0.1.0" });
  assert.equal(made(), 0);
});

test("vendor/lazy-val does what electron-updater asks of it", async () => {
  const { Lazy } = require("../../vendor/lazy-val") as { Lazy: new <T>(create: () => Promise<T>) => { hasValue: boolean; value: Promise<T> } };
  let made = 0;
  const lazy = new Lazy(() => Promise.resolve(++made));
  assert.equal(lazy.hasValue, false);
  assert.equal(await lazy.value, 1);
  assert.equal(await lazy.value, 1);
  assert.equal(lazy.hasValue, true);
  lazy.value = Promise.resolve(7);
  assert.equal(await lazy.value, 7);
  assert.equal(made, 1);
});
