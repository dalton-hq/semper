#!/usr/bin/env python3
"""Tries Semper's own update on a Mac, for real, against a stand-in for GitHub (DECISIONS 406).

Run it through make desktop-update-check. It takes the app that target puts
together, makes four signed copies of it (0.1.1 to 0.1.4), opens the first and
clicks what a person clicks:

1. 0.1.1 to 0.1.2: Check now, then Restart to update. The whole app is
   downloaded, and the new one opens by itself.
2. 0.1.2 to 0.1.3: the same, and only the parts that changed are downloaded.
3. 0.1.4 with one changed byte, then 0.1.4 that Dalton did not sign: both are
   refused with a reason, and 0.1.3 goes on.

It also reads every request the app made: where it went and what it said.

macOS opens the updated app without this script's environment. So a trial app
carries its home, port, browser data and name inside it (dist/trial.js), and
has a bundle id and a download folder of its own: it can never open the Semper
you use. Its daemon plays the demo and asks only the stand-in. Everything it
made is deleted at the end, unless --keep.
"""

from __future__ import annotations

import argparse
import http.server
import json
import os
import plistlib
import re
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import threading
import time
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

DESKTOP = Path(__file__).resolve().parents[1]
ROOT = DESKTOP.parents[1]
sys.path.insert(0, str(ROOT / "tools" / "release"))
import macsign  # noqa: E402
from release import MODULE  # noqa: E402

TRIAL_ID = "ai.daltonhq.semper.trial"
TRIAL_CACHE = "semper-trial-updater"
REPO = "/dalton-hq/semper/releases"
FIRST, SECOND, THIRD, REFUSED = "0.1.1", "0.1.2", "0.1.3", "0.1.4"
# What a request may say of this computer: nothing.
MAY_SEND = {"host", "connection", "user-agent", "accept", "accept-encoding", "cache-control", "range"}
CLEAN_UP = [
    f"Library/Caches/{TRIAL_CACHE}", f"Library/Caches/{TRIAL_ID}", f"Library/Caches/{TRIAL_ID}.ShipIt",
    f"Library/HTTPStorages/{TRIAL_ID}", f"Library/Preferences/{TRIAL_ID}.plist", f"Library/Saved Application State/{TRIAL_ID}.savedState",
]


class Wrong(Exception):
    """Something is not as it should be."""


def say(line: str) -> None:
    print(line, flush=True)


def free_port() -> int:
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def run(*args: object, **kw) -> str:
    r = subprocess.run([str(a) for a in args], capture_output=True, text=True, **kw)
    if r.returncode != 0:
        raise Wrong(f"{' '.join(str(a) for a in args[:3])} failed: {(r.stderr or r.stdout).strip()[-800:]}")
    return r.stdout


class GitHub:
    """Semper's releases, as github.com and api.github.com serve them, with a download sent on to another address."""

    def __init__(self, files: Path):
        self.files, self.latest, self.broken = files, FIRST, False
        self.asked: list[dict] = []
        gh = self

        class Handler(http.server.BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def log_message(self, *_):
                pass

            def do_GET(self):
                gh.answer(self)

        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.port = self.server.server_address[1]
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def answer(self, h) -> None:
        note = {"path": h.path, "headers": {k.lower(): v for k, v in h.headers.items()}, "sent": 0}
        self.asked.append(note)
        base = f"http://127.0.0.1:{self.port}"
        tag = f"v{self.latest}"
        release = json.dumps({"tag_name": tag, "name": f"Semper {self.latest}: a trial", "published_at": "2026-12-29T08:00:00Z", "body": ""}).encode()
        if h.path in ("/repos/dalton-hq/semper/releases/latest", "/api/v3/repos/dalton-hq/semper/releases/latest"):
            return self.send(h, note, 200, release)
        if h.path == f"{REPO}.atom":
            entry = f'<entry><title>Semper {self.latest}</title><link rel="alternate" href="{base}{REPO}/tag/{tag}"/><content>A trial.</content></entry>'
            return self.send(h, note, 200, f'<?xml version="1.0"?><feed xmlns="http://www.w3.org/2005/Atom">{entry}</feed>'.encode())
        if m := re.fullmatch(rf"{REPO}/download/v([\d.]+)/([\w.-]+)", h.path):
            if (self.files / m[1] / m[2]).is_file():
                return self.send(h, note, 302, b"", {"Location": f"{base}/blob/{m[1]}/{m[2]}"})
        if (m := re.fullmatch(r"/blob/([\d.]+)/([\w.-]+)", h.path)) and (self.files / m[1] / m[2]).is_file():
            return self.send_file(h, note, self.files / m[1] / m[2])
        self.send(h, note, 404, b"Not Found")

    def send(self, h, note, status, body: bytes, headers: dict | None = None) -> None:
        h.send_response(status)
        for k, v in {"Content-Length": str(len(body)), **(headers or {})}.items():
            h.send_header(k, v)
        h.end_headers()
        h.wfile.write(body)
        note["sent"] += len(body)

    def send_file(self, h, note, path: Path) -> None:
        size = path.stat().st_size
        start, end, status = 0, size - 1, 200
        if m := re.fullmatch(r"bytes=(\d+)-(\d*)", h.headers.get("Range", "")):
            start, end, status = int(m[1]), min(int(m[2] or size - 1), size - 1), 206
        h.send_response(status)
        h.send_header("Content-Length", str(end - start + 1))
        h.send_header("Accept-Ranges", "bytes")
        if status == 206:
            h.send_header("Content-Range", f"bytes {start}-{end}/{size}")
        h.end_headers()
        flip = size // 2 if self.broken and path.suffix == ".zip" else -1
        with open(path, "rb") as f:
            f.seek(start)
            at = start
            while at <= end:
                piece = bytearray(f.read(min(1 << 20, end - at + 1)))
                if at <= flip < at + len(piece):
                    piece[flip - at] ^= 0xFF
                h.wfile.write(piece)
                note["sent"] += len(piece)
                at += len(piece)


TRIAL_JS = """\
// A trial app (scripts/check-update.py): its home, port and browser data are
// its own also after macOS opens it again, and the script clicks through it.
"use strict";
const T = __TRIAL__;
Object.assign(process.env, { SEMPER_HOME: T.home, SEMPER_PORT: String(T.port), SEMPER_QUIET: "1" });
const fs = require("node:fs");
const { app, webContents } = require("electron");
for (const k of ["log", "info", "warn", "error"]) console[k] = (...a) => fs.appendFileSync(T.log, `${new Date().toISOString().slice(11, 23)} ${app.getVersion()} ${a.join(" ")}\\n`);
app.setPath("userData", T.data);
app.commandLine.appendSwitch("use-mock-keychain");
const page = () => webContents.getAllWebContents().find((w) => w.getURL().startsWith(`http://127.0.0.1:${T.port}/`));
const server = require("node:http").createServer((req, res) => {
  let js = "";
  req.on("data", (d) => (js += d)).on("end", async () => {
    try {
      if (req.url === "/quit") return res.end("{}"), app.quit();
      const w = page();
      if (!w) throw new Error("no page yet");
      if (req.url === "/picture") return res.end((await w.capturePage()).toPNG());
      const said = req.url === "/page" ? await w.executeJavaScript(js, true) : null;
      res.end(JSON.stringify({ version: app.getVersion(), pid: process.pid, said }));
    } catch (e) {
      res.statusCode = 500;
      res.end(String(e));
    }
  });
});
const listen = () => server.listen(T.control, "127.0.0.1");
server.on("error", () => setTimeout(listen, 200));
listen();
require("./main.js");
"""


class Trial:
    def __init__(self, work: Path, base: Path, go: str, pnpm: str):
        self.work, self.base, self.go, self.pnpm = work, base, go, pnpm
        self.releases = work / "releases"
        self.releases.mkdir()
        self.app = work / "Applications" / "Semper.app"
        self.github = GitHub(self.releases)
        self.home, self.port, self.control = work / "home", free_port(), free_port()
        self.log = work / "app.log"
        self.plan = macsign.plan_from_env({k: v for k, v in os.environ.items() if "NOTARY" not in k}, macsign.run_command)
        if not self.plan.identity or self.plan.identity == "-":
            raise Wrong("It needs a Developer ID in the keychain: macOS updates an app only from the same signer (docs/RELEASING.md, section C).")
        # The same signature as a release's, without Apple's timestamp: a trial needs none.
        self.plan = macsign.Plan(self.plan.identity, self.plan.label, self.plan.keychain, None, check=True)

    # Making the trial releases ------------------------------------------------

    def overlay(self) -> Path:
        """The daemon, with the demo's agents and the stand-in's address for GitHub's. The sources stay as they are."""
        # The daemon the app starts gets no --provider, so its default becomes the demo's.
        default = next(iter(re.findall(r'&providerName, "provider", "\w*"', (ROOT / "internal/cli/serve.go").read_text())), "the --provider flag")
        changes = {
            "internal/versioncheck/client.go": [(
                '	if o.URL == "" {\n		o.URL = LatestURL\n	}\n',
                f'	o.URL, o.Policy.AllowLoopback = "http://127.0.0.1:{self.github.port}"+LatestPath, true\n')],
            "internal/cli/serve.go": [
                (default, '&providerName, "provider", "mock"'),
                ('versionChecker(d, home, providerName == "mock")', "versionChecker(d, home, false)")],
        }
        replace = {}
        for name, edits in changes.items():
            text = (ROOT / name).read_text()
            for old, new in edits:
                if text.count(old) != 1:
                    raise Wrong(f"{name} no longer has {old.strip()!r} once: teach check-update.py the new line.")
                text = text.replace(old, new)
            path = self.work / name.replace("/", "_")
            path.write_text(text)
            replace[str(ROOT / name)] = str(path)
        out = self.work / "overlay.json"
        out.write_text(json.dumps({"Replace": replace}))
        return out

    def make(self, version: str, overlay: Path) -> None:
        folder = self.work / "made" / version
        folder.mkdir(parents=True)
        app = folder / "Semper.app"
        run("cp", "-cR", self.base, app)  # a copy that takes no room on APFS
        res = app / "Contents" / "Resources"
        flags = f"-s -w -X {MODULE}/internal/cli.version={version} -X {MODULE}/internal/cli.commit=trial -X {MODULE}/internal/cli.channel=release"
        run(self.go, "build", "-trimpath", "-overlay", overlay, "-ldflags", flags, "-o", res / "bin" / "semper", "./cmd/semper",
            cwd=ROOT, env={**os.environ, "CGO_ENABLED": "0"})
        facts = {"home": str(self.home), "data": str(self.work / "data"), "port": self.port, "control": self.control, "log": str(self.log)}
        (res / "app" / "dist" / "trial.js").write_text(TRIAL_JS.replace("__TRIAL__", json.dumps(facts)))
        package = json.loads((res / "app" / "package.json").read_text())
        (res / "app" / "package.json").write_text(json.dumps({**package, "version": version, "main": "dist/trial.js"}))
        (res / "app-update.yml").write_text(
            f"provider: github\nowner: dalton-hq\nrepo: semper\nprotocol: http\nhost: 127.0.0.1:{self.github.port}\nupdaterCacheDirName: {TRIAL_CACHE}\n")
        info = app / "Contents" / "Info.plist"
        plist = plistlib.loads(info.read_bytes())
        plist.update(CFBundleIdentifier=TRIAL_ID, CFBundleShortVersionString=version, CFBundleVersion=version)
        info.write_bytes(plistlib.dumps(plist))
        # The one to refuse is signed as anyone could: by nobody.
        macsign.sign_app(macsign.check_plan() if version == REFUSED else self.plan, app, DESKTOP / "build" / "entitlements.mac.plist", macsign.run_command)
        if version == FIRST:
            return
        out = self.releases / version
        out.mkdir()
        zipped = out / f"Semper-{version}-mac-arm64.zip"
        run("ditto", "-c", "-k", "--sequesterRsrc", "--keepParent", app, zipped)
        run(self.pnpm, "exec", "node", "scripts/mac-feed.mjs", zipped, version, cwd=DESKTOP)

    # Using it -----------------------------------------------------------------

    def ask(self, path: str, js: str = "") -> bytes:
        with urllib.request.urlopen(f"http://127.0.0.1:{self.control}{path}", js.encode(), timeout=10) as r:
            return r.read()

    def page(self, js: str):
        return json.loads(self.ask("/page", js))

    def answers(self) -> bool:
        try:
            self.ask("/")
            return True
        except (OSError, ValueError):
            return False

    def until(self, what: str, check, within: float):
        """check's answer once it is one, and how long that took."""
        start, last = time.monotonic(), "nothing yet"
        while time.monotonic() - start < within:
            try:
                if got := check():
                    return got, time.monotonic() - start
                last = got
            except (OSError, ValueError) as e:
                last = e
            time.sleep(0.05)
        raise Wrong(f"{what}: not within {within:.0f} s ({last})")

    def has(self, text: str):
        return self.page(f"document.body.innerText.includes({json.dumps(text)})")["said"]

    def click(self, name: str) -> None:
        js = f"""(() => {{ const b = [...document.querySelectorAll("button, [role=tab]")].find((b) => b.innerText.trim().split("\\n")[0] === {json.dumps(name)} && !b.disabled);
          if (b) b.click(); return !!b; }})()"""
        self.until(f"no {name!r} to click", lambda: self.page(js)["said"], 15)

    def open_version(self, version: str) -> None:
        self.until("Semper's page", lambda: self.page("location.href")["version"] == version, 40)
        self.click("Settings")
        self.click("Version")
        self.until(f"Settings, Version of {version}", lambda: self.has(f"Semper {version}"), 15)

    def picture(self, name: str) -> None:
        time.sleep(0.5)  # a window behind the others draws a moment later
        (self.work / "pictures").mkdir(exist_ok=True)
        (self.work / "pictures" / f"{name}.png").write_bytes(self.ask("/picture"))

    def update(self, old: str, new: str) -> int:
        """Check now, then Restart to update. The bytes it downloaded."""
        self.github.latest = new
        self.github.asked.clear()
        before = self.page("1")["pid"]
        self.click("Check now")
        _, took = self.until(f"{new} ready", lambda: self.has(f"Semper {new} is ready."), 60)
        self.until("the sidebar says so too", lambda: self.page("document.querySelector('.sb-version')?.innerText")["said"] == f"Semper {new} is ready. Restart to update", 5)
        self.picture(f"{new}-ready")
        self.only_what_it_should()
        size = sum(a["sent"] for a in self.github.asked)
        whole = (self.releases / new / f"Semper-{new}-mac-arm64.zip").stat().st_size
        say(f"   downloaded {size / 1e6:.1f} MB of {whole / 1e6:.0f} MB, ready {took:.1f} s after Check now")
        self.click("Restart to update")
        _, ready = self.until(f"{old} closes", lambda: not self.answers(), 120)
        _, closed = self.until(f"{new} opens by itself", lambda: (p := self.page("document.querySelector('nav') !== null"))["version"] == new and p["said"], 60)
        if self.page("1")["pid"] == before:
            raise Wrong("the same process answers")
        inside = plistlib.loads((self.app / "Contents" / "Info.plist").read_bytes())["CFBundleShortVersionString"]
        daemon = run(self.app / "Contents/Resources/bin/semper", "version", env={**os.environ, "SEMPER_HOME": str(self.home)}).strip()
        if inside != new or f"semper {new} " not in daemon:
            raise Wrong(f"the app on disk is {inside}, its daemon says {daemon}")
        run("codesign", "--verify", "--deep", "--strict", self.app)
        self.open_version(new)  # the daemon that answers is the new one too
        say(f"   {new} was open {ready + closed:.1f} s after the click: macOS checked it for {ready:.1f} s, then Semper was closed for {closed:.1f} s")
        return size

    def refuse(self, words: str, again: str, goes_on: str) -> None:
        self.click(again)
        if again != "Restart to update":
            _, took = self.until("an answer", lambda: self.has(words) or self.has(f"Semper {REFUSED} is ready."), 60)
            if not self.has(words):
                self.click("Restart to update")
        _, took = self.until(f"it says {words!r}", lambda: self.has(words), 90)
        if self.page("1")["version"] != goes_on or not self.has("Try again"):
            raise Wrong(f"{goes_on} did not go on")
        say(f"   {words}")

    def only_what_it_should(self) -> None:
        for a in self.github.asked:
            extra = set(a["headers"]) - MAY_SEND
            if extra or not a["headers"].get("user-agent", "").startswith("semper/"):
                raise Wrong(f"{a['path']} was asked with {sorted(extra) or a['headers'].get('user-agent')}")

    def check(self) -> None:
        overlay = self.overlay()
        start = time.monotonic()
        with ThreadPoolExecutor(4) as pool:
            list(pool.map(lambda v: self.make(v, overlay), [FIRST, SECOND, THIRD, REFUSED]))
        say(f"Four trial apps, signed with a Developer ID, in {time.monotonic() - start:.0f} s")
        self.app.parent.mkdir()
        run("cp", "-cR", self.work / "made" / FIRST / "Semper.app", self.app)
        run("open", "-g", "-n", self.app)
        self.open_version(FIRST)
        say(f"1. {FIRST} to {SECOND}")
        first = self.update(FIRST, SECOND)
        say(f"2. {SECOND} to {THIRD}")
        second = self.update(SECOND, THIRD)
        if second > first / 2:
            raise Wrong("the second update downloaded most of the app again")
        say(f"3. {REFUSED} is refused, and {THIRD} goes on")
        self.github.latest, self.github.broken = REFUSED, True
        self.refuse("The download was not the file Semper released, so it was not opened.", "Check now", THIRD)
        self.picture("refused")
        self.github.broken = False
        self.refuse("The download was not signed by Dalton AI, so it was not installed.", "Try again", THIRD)
        self.only_what_it_should()

    # Cleaning up --------------------------------------------------------------

    def stop(self) -> None:
        try:
            self.ask("/quit")
        except (OSError, ValueError):
            pass
        for sig in (0, signal.SIGTERM, signal.SIGKILL):
            for _ in range(20):
                # Only what runs from this trial's own folder.
                mine = [int(line.split(None, 1)[0]) for line in run("ps", "-axo", "pid=,command=").splitlines()
                        if f"{self.work.name}/" in line and "check-update.py" not in line]
                if not mine:
                    return
                time.sleep(0.25)
            for pid in mine:
                try:
                    os.kill(pid, sig)
                except ProcessLookupError:
                    pass


def main() -> int:
    p = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    p.add_argument("--app", default=str(DESKTOP / "out" / "Semper.app"), help="the app to make the trials from")
    p.add_argument("--go", default=os.environ.get("GO", "go"))
    p.add_argument("--pnpm", default=os.environ.get("PNPM", "pnpm"))
    p.add_argument("--keep", action="store_true", help="keep the trial's folder: its apps, log and pictures")
    args = p.parse_args()
    # Short: the daemon's socket path must fit 104 bytes.
    work = Path(tempfile.mkdtemp(prefix="semper-up.")).resolve()
    trial = None
    try:
        trial = Trial(work, Path(args.app), args.go, args.pnpm)
        trial.check()
        say("Semper updates itself, downloads only what changed, and refuses what Dalton did not release.")
        return 0
    except (Wrong, macsign.SignError) as e:
        say(f"check-update: {e}")
        if trial:
            try:
                say("--- the page\n" + str(trial.page("location.pathname + '\\n' + document.body.innerText.slice(0, 1500)")["said"]))
                trial.picture("failed")
            except (OSError, ValueError):
                say("--- no page answers")
        for log in (work / "app.log", work / "home" / "logs" / "semper.log"):
            if log.is_file():
                say(f"--- {log.name}\n" + "\n".join(log.read_text().splitlines()[-40:]))
        return 1
    finally:
        if trial:
            trial.stop()
        subprocess.run(["launchctl", "remove", f"{TRIAL_ID}.ShipIt"], capture_output=True)
        for name in CLEAN_UP:  # each has the trial's own name in it
            path = Path.home() / name
            shutil.rmtree(path) if path.is_dir() else path.unlink(missing_ok=True)
        if args.keep:
            say(f"Kept {work}")
        else:
            shutil.rmtree(work, ignore_errors=True)


if __name__ == "__main__":
    sys.exit(main())
